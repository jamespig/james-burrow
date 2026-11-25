package registration

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
)

type captureMail struct{ tokens []string }

func (c *captureMail) SendVerification(_ context.Context, _, token string) error {
	c.tokens = append(c.tokens, token)
	return nil
}
func TestIntegrationRegistrationHTTP(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set TEST_DATABASE_URL to a disposable test database")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	b := make([]byte, 8)
	if _, err = rand.Read(b); err != nil {
		t.Fatal(err)
	}
	schema := "jam10_" + hex.EncodeToString(b)
	if _, err = db.Exec("CREATE SCHEMA " + schema); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if _, err := db.Exec("DROP SCHEMA " + schema + " CASCADE"); err != nil {
			t.Errorf("cleanup: %v", err)
		}
	}()
	if _, err = db.Exec("SET search_path TO " + schema); err != nil {
		t.Fatal(err)
	}
	if err = goose.SetDialect("postgres"); err != nil {
		t.Fatal(err)
	}
	if err = goose.Up(db, filepath.Join("..", "..", "migrations")); err != nil {
		t.Fatal(err)
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal("invalid test url")
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	mail := &captureMail{}
	h := Handler{Service: New(pool, mail)}
	request := func(fn http.HandlerFunc, body string) *httptest.ResponseRecorder {
		rr := httptest.NewRecorder()
		fn(rr, httptest.NewRequest("POST", "/", strings.NewReader(body)))
		return rr
	}
	blocked := request(h.Register, `{"email":"blocked@example.com"}`)
	if blocked.Code != http.StatusAccepted {
		t.Fatalf("blocked status %d", blocked.Code)
	}
	var count int
	if err = pool.QueryRow(context.Background(), `SELECT count(*) FROM users`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("blocked account created count=%d err=%v", count, err)
	}
	if _, err = pool.Exec(context.Background(), `INSERT INTO registration_allowlist(email) VALUES ('test@example.com')`); err != nil {
		t.Fatal(err)
	}
	elevated := request(h.Register, `{"email":"test@example.com","role":"admin"}`)
	if elevated.Code != http.StatusBadRequest {
		t.Fatalf("role field accepted: %d", elevated.Code)
	}
	created := request(h.Register, `{"email":" Test@Example.COM "}`)
	if created.Code != http.StatusAccepted || blocked.Body.String() != created.Body.String() {
		t.Fatalf("unexpected response %d %s", created.Code, created.Body.String())
	}
	if len(mail.tokens) != 1 {
		t.Fatalf("emails=%d", len(mail.tokens))
	}
	old := mail.tokens[0]
	if err = pool.QueryRow(context.Background(), `SELECT count(*) FROM users`).Scan(&count); err != nil || count != 0 {
		t.Fatal("created account before verification")
	}
	if err = pool.QueryRow(context.Background(), `SELECT count(*) FROM password_credentials`).Scan(&count); err != nil || count != 0 {
		t.Fatal("created credentials before verification")
	}
	dup := request(h.Register, `{"email":"test@example.com"}`)
	if dup.Body.String() != created.Body.String() || len(mail.tokens) != 1 {
		t.Fatal("duplicate response or mail differs")
	}
	request(h.Resend, `{"email":"test@example.com"}`)
	if len(mail.tokens) != 1 {
		t.Fatal("resend rate limit failed")
	}
	if _, err = pool.Exec(context.Background(), `UPDATE pending_registrations SET created_at=now()-interval '6 minutes' WHERE token_hash=$1`, hashToken(old)); err != nil {
		t.Fatal(err)
	}
	request(h.Resend, `{"email":"test@example.com"}`)
	if len(mail.tokens) != 2 {
		t.Fatal("resend did not deliver")
	}
	newToken := mail.tokens[1]
	oldBody, _ := json.Marshal(map[string]string{"token": old, "password": "long-password-123", "display_name": "Test"})
	oldResult := request(h.Verify, string(oldBody))
	if oldResult.Code != http.StatusBadRequest {
		t.Fatalf("old token accepted %d", oldResult.Code)
	}
	invalidBody, _ := json.Marshal(map[string]string{"token": newToken, "password": "short", "display_name": "Test"})
	if got := request(h.Verify, string(invalidBody)).Code; got != 400 {
		t.Fatalf("invalid password accepted: %d", got)
	}
	roleBody, _ := json.Marshal(map[string]string{"token": newToken, "password": "long-password-123", "display_name": "Test", "role": "admin"})
	if got := request(h.Verify, string(roleBody)).Code; got != 400 {
		t.Fatalf("role accepted: %d", got)
	}
	newBody, _ := json.Marshal(map[string]string{"token": newToken, "password": "long-password-123", "display_name": "Test"})
	var wg sync.WaitGroup
	results := make(chan int, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); results <- request(h.Verify, string(newBody)).Code }()
	}
	wg.Wait()
	close(results)
	success, bad := 0, 0
	for code := range results {
		if code == 204 {
			success++
		} else if code == 400 {
			bad++
		} else {
			t.Fatalf("unexpected verify status %d", code)
		}
	}
	if success != 1 || bad != 1 {
		t.Fatalf("concurrent verify success=%d failure=%d", success, bad)
	}
	var verified bool
	var role, stored string
	if err = pool.QueryRow(context.Background(), `SELECT u.email_verified_at IS NOT NULL,u.role,p.password_hash FROM users u JOIN password_credentials p ON p.user_id=u.id WHERE u.email='test@example.com'`).Scan(&verified, &role, &stored); err != nil || !verified || role != "member" || !strings.HasPrefix(stored, "$argon2id$") {
		t.Fatal("account state incorrect")
	}

	if _, err = pool.Exec(context.Background(), `INSERT INTO registration_allowlist(email) VALUES ('expired@example.com')`); err != nil {
		t.Fatal(err)
	}
	request(h.Register, `{"email":"expired@example.com"}`)
	if len(mail.tokens) != 3 {
		t.Fatal("missing expiry test token")
	}
	expired := mail.tokens[2]
	if _, err = pool.Exec(context.Background(), `UPDATE pending_registrations SET created_at=now()-interval '2 days', expires_at=now()-interval '1 second' WHERE token_hash=$1`, hashToken(expired)); err != nil {
		t.Fatal(err)
	}
	expiredBody, _ := json.Marshal(map[string]string{"token": expired, "password": "long-password-123", "display_name": "Expired"})
	if result := request(h.Verify, string(expiredBody)); result.Code != http.StatusBadRequest {
		t.Fatalf("expired token accepted: %d", result.Code)
	}
	request(h.Resend, `{"email":"expired@example.com"}`)
	if len(mail.tokens) != 4 {
		t.Fatal("expired token could not be replaced")
	}
	if err = pool.QueryRow(context.Background(), `SELECT count(*) FROM pending_registrations WHERE token_hash=$1`, hashToken(expired)).Scan(&count); err != nil || count != 0 {
		t.Fatal("expired token was not replaced")
	}
	if _, err = pool.Exec(context.Background(), `DELETE FROM registration_allowlist WHERE email='expired@example.com'`); err != nil {
		t.Fatal(err)
	}
	removedBody, _ := json.Marshal(map[string]string{"token": mail.tokens[3], "password": "long-password-123", "display_name": "Test"})
	if got := request(h.Verify, string(removedBody)).Code; got != 400 {
		t.Fatalf("removed allowlist email accepted: %d", got)
	}
	if bytes.Contains(created.Body.Bytes(), []byte(newToken)) {
		t.Fatal("response exposed verification token")
	}
}

// TestIntegrationCleanupExpired uses the same isolated schema as other tests.
func TestIntegrationCleanupExpired(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set TEST_DATABASE_URL to a disposable test database")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	b := make([]byte, 8)
	if _, err = rand.Read(b); err != nil {
		t.Fatal(err)
	}
	schema := "jam10_cleanup_" + hex.EncodeToString(b)
	if _, err = db.Exec("CREATE SCHEMA " + schema); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if _, err := db.Exec("DROP SCHEMA " + schema + " CASCADE"); err != nil {
			t.Errorf("cleanup schema: %v", err)
		}
	}()
	if _, err = db.Exec("SET search_path TO " + schema); err != nil {
		t.Fatal(err)
	}
	if err = goose.SetDialect("postgres"); err != nil {
		t.Fatal(err)
	}
	if err = goose.Up(db, filepath.Join("..", "..", "migrations")); err != nil {
		t.Fatal(err)
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal("invalid test database URL")
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	ctx := context.Background()
	_, err = pool.Exec(ctx, `INSERT INTO pending_registrations(email,token_hash,created_at,expires_at) VALUES
		('expired1@example.test','hash1',now()-interval '2 days',now()-interval '1 hour'),
		('expired2@example.test','hash2',now()-interval '2 days',now()-interval '1 minute'),
		('live@example.test','hash3',now(),now()+interval '1 hour');
		INSERT INTO registration_allowlist(email) VALUES ('expired1@example.test');
		INSERT INTO users(id,email,display_name,email_verified_at) VALUES ('00000000-0000-4000-8000-000000000001','member@example.test','member',now())`)
	if err != nil {
		t.Fatal(err)
	}
	// A concurrent refresh or verification holds its row lock. Cleanup skips it.
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `SELECT 1 FROM pending_registrations WHERE email='expired1@example.test' FOR UPDATE`); err != nil {
		t.Fatal(err)
	}
	n, err := CleanupExpiredBatch(ctx, pool, 1)
	if err != nil || n != 1 {
		t.Fatalf("first batch n=%d err=%v", n, err)
	}
	n, err = CleanupExpiredBatch(ctx, pool, 1)
	if err != nil || n != 0 {
		t.Fatalf("locked row was not skipped n=%d err=%v", n, err)
	}
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	n, err = CleanupExpiredBatch(ctx, pool, 1)
	if err != nil || n != 1 {
		t.Fatalf("second batch n=%d err=%v", n, err)
	}
	n, err = CleanupExpiredBatch(ctx, pool, 1)
	if err != nil || n != 0 {
		t.Fatalf("cleanup is not idempotent n=%d err=%v", n, err)
	}
	var live, users, allow int
	if err = pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM pending_registrations WHERE email='live@example.test'),(SELECT count(*) FROM users),(SELECT count(*) FROM registration_allowlist)`).Scan(&live, &users, &allow); err != nil || live != 1 || users != 1 || allow != 1 {
		t.Fatalf("cleanup changed protected data live=%d users=%d allow=%d err=%v", live, users, allow, err)
	}
	if _, err = CleanupExpiredBatch(ctx, pool, 0); !errors.Is(err, ErrInvalidInput) {
		t.Fatal("invalid batch limit accepted")
	}
	// A cleaned-up email can request a fresh link and complete registration.
	mail := &captureMail{}
	svc := New(pool, mail)
	if err = svc.Register(ctx, "expired1@example.test"); err != nil || len(mail.tokens) != 1 {
		t.Fatal("could not register again")
	}
	if err = svc.Complete(ctx, mail.tokens[0], "long-password-123", "Test"); err != nil {
		t.Fatal("could not complete after cleanup")
	}
	// Exercise the actual command across more than one batch.
	if _, err = pool.Exec(ctx, `INSERT INTO pending_registrations(email,token_hash,created_at,expires_at)
		SELECT 'batch-' || i || '@example.test', 'batch-' || i, now()-interval '2 days', now()-interval '1 hour'
		FROM generate_series(1,501) AS i`); err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal("invalid test database URL")
	}
	query := u.Query()
	query.Set("search_path", schema)
	u.RawQuery = query.Encode()
	cmd := exec.Command("go", "run", "../../cmd/cleanup-registrations")
	cmd.Env = append(os.Environ(), "DATABASE_URL="+u.String(), "PORT=8080")
	output, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(output), "removed: 501") {
		t.Fatalf("cleanup command failed, expected 501 removals: %v", err)
	}
	var remaining int
	if err = pool.QueryRow(ctx, `SELECT count(*) FROM pending_registrations WHERE email LIKE 'batch-%'`).Scan(&remaining); err != nil || remaining != 0 {
		t.Fatal("command left expired rows")
	}
}
