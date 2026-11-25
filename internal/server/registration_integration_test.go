package server

import (
	"context"
	"crypto/rand"
	"database/sql"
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
	srv := httptest.NewServer(NewHandler(pool.Ping, registration.Handler{Service: registration.New(pool, mail)}))
	defer srv.Close()
	post := func(path, body string) int {
		res, err := http.Post(srv.URL+path, "application/json", strings.NewReader(body))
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
	var role string
	var verified bool
	if err := pool.QueryRow(context.Background(), `SELECT role,email_verified_at IS NOT NULL FROM users WHERE email='person@example.com'`).Scan(&role, &verified); err != nil || role != "member" || !verified {
		t.Fatalf("role=%s verified=%v err=%v", role, verified, err)
	}
}
