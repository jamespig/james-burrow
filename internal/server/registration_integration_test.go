package server

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/jamespig/james-burrow/internal/auth"
	"github.com/jamespig/james-burrow/internal/management"
	"github.com/jamespig/james-burrow/internal/registration"
	"github.com/pressly/goose/v3"
)

type capture struct{ token string }

func (c *capture) SendVerification(_ context.Context, _, token string) error {
	c.token = token
	return nil
}
func TestIntegrationRegistrationRouter(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set TEST_DATABASE_URL")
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
	schema := "jam10_router_" + hex.EncodeToString(b)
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
		t.Fatal("invalid test database")
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if _, err = pool.Exec(context.Background(), `INSERT INTO registration_allowlist(email) VALUES ('person@example.com')`); err != nil {
		t.Fatal(err)
	}
	mail := &capture{}
	key := base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat("t", 32)))
	keys, err := auth.NewKeys("test", key, "", "")
	if err != nil {
		t.Fatal(err)
	}
	loginHandler := auth.Handler{Service: &auth.Service{Pool: pool, Keys: keys}}
	mux := http.NewServeMux()
	mux.Handle("/", NewHandler(pool.Ping, registration.Handler{Service: registration.New(pool, mail)}))
	mux.HandleFunc("POST /auth/login", loginHandler.Login)
	mux.Handle("GET /test/member", loginHandler.Protect(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }), false))
	mux.Handle("GET /test/admin", loginHandler.Protect(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }), true))
	srv := httptest.NewServer(mux)
	defer srv.Close()
	post := func(path, body string) int {
		req, err := http.NewRequest("POST", srv.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "https://admin.jamespig.com")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		_, _ = io.Copy(io.Discard, res.Body)
		return res.StatusCode
	}
	if code := post("/auth/register", `{"email":"blocked@example.com"}`); code != 202 {
		t.Fatal(code)
	}
	if code := post("/auth/register", `{"email":"person@example.com","role":"admin"}`); code != 400 {
		t.Fatal(code)
	}
	if code := post("/auth/register", `{"email":"person@example.com"}`); code != 202 {
		t.Fatal(code)
	}
	if mail.token == "" {
		t.Fatal("missing verification message")
	}
	payload, _ := json.Marshal(map[string]string{"token": mail.token, "password": "long-password-123", "display_name": "P"})
	if code := post("/auth/email/verify", string(payload)); code != 204 {
		t.Fatal(code)
	}

	var initialRole string
	if err := pool.QueryRow(context.Background(), `SELECT role FROM users WHERE email='person@example.com'`).Scan(&initialRole); err != nil || initialRole != "member" {
		t.Fatal("registered role is not member")
	}
	// A legacy unverified account with a correct password must not log in.
	if _, err := pool.Exec(context.Background(), `UPDATE users SET email_verified_at=NULL WHERE email='person@example.com'`); err != nil {
		t.Fatal(err)
	}
	if code := post("/auth/login", `{"email":"person@example.com","password":"long-password-123"}`); code != http.StatusUnauthorized {
		t.Fatalf("unverified login status %d", code)
	}
	var count int
	if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM sessions`).Scan(&count); err != nil || count != 0 {
		t.Fatal("unverified login created a session")
	}
	if _, err := pool.Exec(context.Background(), `UPDATE users SET email_verified_at=now() WHERE email='person@example.com'`); err != nil {
		t.Fatal(err)
	}
	loginReq, err := http.NewRequest("POST", srv.URL+"/auth/login", strings.NewReader(`{"email":"person@example.com","password":"long-password-123"}`))
	if err != nil {
		t.Fatal(err)
	}
	loginReq.Header.Set("Origin", "https://admin.jamespig.com")
	loginReq.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(loginReq)
	if err != nil {
		t.Fatal(err)
	}
	var login auth.Result
	err = json.NewDecoder(resp.Body).Decode(&login)
	resp.Body.Close()
	if err != nil || resp.StatusCode != http.StatusOK || login.AccessToken == "" {
		t.Fatal("verified login failed")
	}
	protected := func(path string) int {
		req, err := http.NewRequest("GET", srv.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+login.AccessToken)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		return res.StatusCode
	}
	if protected("/test/member") != 204 || protected("/test/admin") != 403 {
		t.Fatal("member role authorization failed")
	}
	changed, err := management.New(pool).SetRole(context.Background(), "person@example.com", "admin")
	if err != nil || !changed {
		t.Fatal("admin role assignment failed")
	}
	if protected("/test/admin") != 204 {
		t.Fatal("admin authorization failed")
	}
	var role string
	var verified bool
	if err := pool.QueryRow(context.Background(), `SELECT role,email_verified_at IS NOT NULL FROM users WHERE email='person@example.com'`).Scan(&role, &verified); err != nil || role != "admin" || !verified {
		t.Fatalf("role=%s verified=%v err=%v", role, verified, err)
	}
}
