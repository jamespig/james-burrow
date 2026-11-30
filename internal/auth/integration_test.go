package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/jamespig/james-burrow/internal/registration"
	"github.com/pressly/goose/v3"
	"golang.org/x/crypto/argon2"
)

type captureMail struct{ token string }

func (c *captureMail) SendVerification(_ context.Context, _ string, token string) error {
	c.token = token
	return nil
}

func TestIntegrationLoginSession(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set TEST_DATABASE_URL")
	}
	ctx := context.Background()
	db, e := sql.Open("pgx", dsn)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	b := make([]byte, 8)
	if _, e = rand.Read(b); e != nil {
		t.Fatal(e)
	}
	schema := "jam11_" + hex.EncodeToString(b)
	if _, e = db.Exec("CREATE SCHEMA " + schema); e != nil {
		t.Fatal(e)
	}
	defer db.Exec("DROP SCHEMA " + schema + " CASCADE")
	if _, e = db.Exec("SET search_path TO " + schema); e != nil {
		t.Fatal(e)
	}
	if e = goose.SetDialect("postgres"); e != nil {
		t.Fatal(e)
	}
	if e = goose.Up(db, filepath.Join("..", "..", "migrations")); e != nil {
		t.Fatal(e)
	}
	cfg, e := pgxpool.ParseConfig(dsn)
	if e != nil {
		t.Fatal(e)
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	cfg.ConnConfig.RuntimeParams["timezone"] = "America/New_York"
	pool, e := pgxpool.NewWithConfig(ctx, cfg)
	if e != nil {
		t.Fatal(e)
	}
	defer pool.Close()
	// Seven days means exactly 168 hours even across a daylight-saving transition.
	var elapsed float64
	if e = pool.QueryRow(ctx, `SELECT EXTRACT(EPOCH FROM ((TIMESTAMPTZ '2026-03-07 12:00:00 America/New_York' + interval '168 hours') - TIMESTAMPTZ '2026-03-07 12:00:00 America/New_York'))`).Scan(&elapsed); e != nil || elapsed != 604800 {
		t.Fatal("session duration varies across DST")
	}

	salt := []byte("0123456789abcdef")
	hash := argon2.IDKey([]byte("long-password-123"), salt, 2, 19456, 1, 32)
	encoded := "$argon2id$v=19$m=19456,t=2,p=1$" + base64.RawStdEncoding.EncodeToString(salt) + "$" + base64.RawStdEncoding.EncodeToString(hash)
	_, e = pool.Exec(ctx, `INSERT INTO users(id,email,display_name,email_verified_at) VALUES ('00000000-0000-4000-8000-000000000001','person@example.com','Person',now())`)
	if e != nil {
		t.Fatal(e)
	}
	_, e = pool.Exec(ctx, `INSERT INTO password_credentials(user_id,password_hash) VALUES ('00000000-0000-4000-8000-000000000001',$1)`, encoded)
	if e != nil {
		t.Fatal(e)
	}
	// Exercise JAM-10 registration with its real password encoder.
	_, e = pool.Exec(ctx, `INSERT INTO registration_allowlist(email) VALUES ('registered@example.com')`)
	if e != nil {
		t.Fatal(e)
	}
	mail := &captureMail{}
	reg := registration.New(pool, mail)
	if e = reg.Register(ctx, "registered@example.com"); e != nil {
		t.Fatal(e)
	}
	if e = reg.Complete(ctx, mail.token, "long-password-123", "Registered"); e != nil {
		t.Fatal(e)
	}
	_, e = pool.Exec(ctx, `DELETE FROM registration_allowlist WHERE email='registered@example.com'`)
	if e != nil {
		t.Fatal(e)
	}
	key := base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat("a", 32)))
	keys, _ := NewKeys("one", key, "", "")
	svc := Service{pool, keys}
	if _, e = svc.Login(ctx, "registered@example.com", "long-password-123"); e != nil {
		t.Fatal("registered member could not log in")
	}
	for _, test := range []struct{ email, password, update string }{
		{"unknown@example.com", "long-password-123", ""}, {"person@example.com", "wrong", ""},
		{"person@example.com", "long-password-123", `UPDATE users SET status='disabled' WHERE email='person@example.com'`},
		{"person@example.com", "long-password-123", `UPDATE users SET status='active',email_verified_at=NULL WHERE email='person@example.com'`},
	} {
		if test.update != "" {
			if _, e = pool.Exec(ctx, test.update); e != nil {
				t.Fatal(e)
			}
		}
		var before, after int
		if e = pool.QueryRow(ctx, `SELECT count(*) FROM sessions`).Scan(&before); e != nil {
			t.Fatal(e)
		}
		if _, e = svc.Login(ctx, test.email, test.password); e != ErrCredentials {
			t.Fatal("invalid credentials accepted")
		}
		if e = pool.QueryRow(ctx, `SELECT count(*) FROM sessions`).Scan(&after); e != nil || before != after {
			t.Fatal("failed login created session")
		}
	}
	if _, e = pool.Exec(ctx, `UPDATE users SET status='active',email_verified_at=now() WHERE email='person@example.com'`); e != nil {
		t.Fatal(e)
	}
	// Force refresh insertion failure to check transaction rollback.
	if _, e = pool.Exec(ctx, `ALTER TABLE refresh_tokens ADD CONSTRAINT reject_test CHECK (false) NOT VALID`); e != nil {
		t.Fatal(e)
	}
	var before, after int
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM sessions`).Scan(&before)
	if _, e = svc.Login(ctx, "person@example.com", "long-password-123"); e == nil {
		t.Fatal("expected transaction failure")
	}
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM sessions`).Scan(&after)
	if before != after {
		t.Fatal("partial session persisted")
	}
	if _, e = pool.Exec(ctx, `ALTER TABLE refresh_tokens DROP CONSTRAINT reject_test`); e != nil {
		t.Fatal(e)
	}
	if _, e = svc.Login(ctx, "person@example.com", "wrong"); e != ErrCredentials {
		t.Fatal("wrong password accepted")
	}
	result, e := svc.Login(ctx, " PERSON@example.com ", "long-password-123")
	if e != nil {
		t.Fatal(e)
	}
	if time.Until(result.SessionExpiresAt) < (7*24*time.Hour - time.Minute) {
		t.Fatal("incorrect session expiry")
	}
	// Verify only the refresh hash is stored, along with exact session lifetime.
	digest := sha256.Sum256([]byte(result.RefreshToken))
	var count int
	if e = pool.QueryRow(ctx, `SELECT count(*) FROM refresh_tokens r JOIN sessions s ON s.id=r.session_id WHERE r.token_hash=$1 AND EXTRACT(EPOCH FROM s.expires_at-s.created_at)=604800`, hex.EncodeToString(digest[:])).Scan(&count); e != nil || count != 1 {
		t.Fatal("refresh hash or expiry incorrect")
	}
	handler := Handler{Service: &svc}
	protected := handler.Protect(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) }), true)
	request := func(token string) int {
		r := httptest.NewRequest("GET", "/test", nil)
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		protected.ServeHTTP(w, r)
		return w.Code
	}
	memberRoute := handler.Protect(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) }), false)
	memberRequest := httptest.NewRequest("GET", "/test-member", nil)
	memberRequest.Header.Set("Authorization", "Bearer "+result.AccessToken)
	memberResponse := httptest.NewRecorder()
	memberRoute.ServeHTTP(memberResponse, memberRequest)
	if memberResponse.Code != 204 {
		t.Fatal("member route rejected")
	}
	invalidID, e := keys.Sign("invalid-uuid", "also-invalid", time.Now())
	if e != nil {
		t.Fatal(e)
	}
	if request(invalidID) != 401 {
		t.Fatal("malformed identifiers accepted")
	}
	if request("") != 401 || request(result.AccessToken) != 403 {
		t.Fatal("member authorization failed")
	}
	login := httptest.NewRecorder()
	handler.Login(login, httptest.NewRequest("POST", "/auth/login", strings.NewReader(`{"email":"person@example.com","password":"bad"}`)))
	var errorBody map[string]any
	if login.Code != 401 || json.Unmarshal(login.Body.Bytes(), &errorBody) != nil || login.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("login failure response invalid")
	}

	success := httptest.NewRecorder()
	handler.Login(success, httptest.NewRequest("POST", "/auth/login", strings.NewReader(`{"email":"person@example.com","password":"long-password-123"}`)))
	var response Result
	if success.Code != 200 || success.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(success.Body.Bytes(), &response) != nil || response.AccessToken == "" || response.RefreshToken == "" || response.TokenType != "Bearer" || response.ExpiresIn != 900 || response.SessionExpiresAt.IsZero() {
		t.Fatal("invalid success response")
	}
	for _, body := range []string{`{"email":"unknown@example.com","password":"long-password-123"}`, `{"email":"person@example.com","password":"wrong"}`} {
		recorder := httptest.NewRecorder()
		handler.Login(recorder, httptest.NewRequest("POST", "/auth/login", strings.NewReader(body)))
		var data struct {
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if recorder.Code != 401 || json.Unmarshal(recorder.Body.Bytes(), &data) != nil || data.Error.Code != "INVALID_CREDENTIALS" || data.Error.Message != "Invalid credentials." {
			t.Fatal("credential failure response differs")
		}
	}
	role, e := svc.Authenticate(ctx, result.AccessToken)
	if e != nil || role != "member" {
		t.Fatal("authentication failed")
	}
	_, e = pool.Exec(ctx, `UPDATE users SET role='admin'`)
	if e != nil {
		t.Fatal(e)
	}
	role, e = svc.Authenticate(ctx, result.AccessToken)
	if e != nil || role != "admin" || request(result.AccessToken) != 204 {
		t.Fatal("role change not observed")
	}
	if _, e = pool.Exec(ctx, `UPDATE users SET role='member' WHERE email='person@example.com'`); e != nil {
		t.Fatal(e)
	}
	if request(result.AccessToken) != 403 {
		t.Fatal("role demotion not observed")
	}
	if _, e = pool.Exec(ctx, `UPDATE users SET status='disabled' WHERE email='person@example.com'`); e != nil {
		t.Fatal(e)
	}
	if request(result.AccessToken) != 401 {
		t.Fatal("disabled user accepted")
	}
	if _, e = pool.Exec(ctx, `UPDATE users SET status='active' WHERE email='person@example.com'`); e != nil {
		t.Fatal(e)
	}
	if _, e = pool.Exec(ctx, `UPDATE sessions SET created_at=now()-interval '8 days',expires_at=now()-interval '1 day' WHERE user_id=(SELECT id FROM users WHERE email='person@example.com')`); e != nil {
		t.Fatal(e)
	}
	if request(result.AccessToken) != 401 {
		t.Fatal("expired session accepted")
	}
	if _, e = pool.Exec(ctx, `UPDATE sessions SET expires_at=now()+interval '1 day' WHERE user_id=(SELECT id FROM users WHERE email='person@example.com')`); e != nil {
		t.Fatal(e)
	}
	_, e = pool.Exec(ctx, `UPDATE sessions SET revoked_at=now()`)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = svc.Authenticate(ctx, result.AccessToken); e != ErrUnauthorized {
		t.Fatal("revoked session accepted")
	}
	pool.Close()
	if request(result.AccessToken) != 503 {
		t.Fatal("database failure must fail closed")
	}
}
