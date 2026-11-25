package server

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/jamespig/james-burrow/internal/maildev"
	"github.com/jamespig/james-burrow/internal/registration"
	"github.com/pressly/goose/v3"
)

// TestIntegrationMailpitDelivery exercises the optional local SMTP service.
func TestIntegrationMailpitDelivery(t *testing.T) {
	if os.Getenv("MAILPIT_E2E") != "1" {
		t.Skip("set MAILPIT_E2E=1 to exercise local Mailpit")
	}
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Fatal("TEST_DATABASE_URL is required")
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
	id := hex.EncodeToString(b)
	schema := "jam10_mail_" + id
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
	email := "test-" + id + "@example.test"
	if _, err = pool.Exec(context.Background(), `INSERT INTO registration_allowlist(email) VALUES ($1)`, email); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(nil)
	_, port, err := net.SplitHostPort(srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	sender := maildev.Mailer{Addr: "127.0.0.1:1025", VerifyURL: "http://localhost:" + port + "/verify-email"}
	srv.Config.Handler = NewHandler(pool.Ping, registration.Handler{Service: registration.New(pool, sender)})
	srv.Start()
	defer srv.Close()
	post := func(path, body string) int {
		resp, err := http.Post(srv.URL+path, "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		_, _ = io.Copy(io.Discard, resp.Body)
		return resp.StatusCode
	}
	body, _ := json.Marshal(map[string]string{"email": email})
	if code := post("/auth/register", string(body)); code != http.StatusAccepted {
		t.Fatalf("registration status: %d", code)
	}
	var message []byte
	for attempt := 0; attempt < 20; attempt++ {
		resp, err := http.Get("http://127.0.0.1:8025/view/latest.txt?" + url.Values{"query": []string{"to:" + email}}.Encode())
		if err == nil {
			message, _ = io.ReadAll(io.LimitReader(resp.Body, 1<<20))
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK && strings.Contains(string(message), email) {
				break
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	link := regexp.MustCompile(`http://localhost:[0-9]+/verify-email#token=[A-Za-z0-9_-]+`).Find(message)
	if len(link) == 0 {
		t.Fatal("verification link not found in local test message")
	}
	u, err := url.Parse(string(link))
	if err != nil || u.RawQuery != "" {
		t.Fatal("invalid verification link")
	}
	fragment, err := url.ParseQuery(u.Fragment)
	if err != nil || fragment.Get("token") == "" {
		t.Fatal("verification token missing")
	}
	page, err := http.Get(srv.URL + u.Path)
	if err != nil {
		t.Fatal(err)
	}
	page.Body.Close()
	if page.StatusCode != http.StatusOK {
		t.Fatalf("verification page status: %d", page.StatusCode)
	}
	payload, _ := json.Marshal(map[string]string{"token": fragment.Get("token"), "password": "long-password-123", "display_name": "Test"})
	if code := post("/auth/email/verify", string(payload)); code != http.StatusNoContent {
		t.Fatalf("verification status: %d", code)
	}
	if code := post("/auth/email/verify", string(payload)); code != http.StatusBadRequest {
		t.Fatalf("replayed token status: %d", code)
	}
	var role string
	var verified bool
	if err := pool.QueryRow(context.Background(), `SELECT role,email_verified_at IS NOT NULL FROM users WHERE email=$1`, email).Scan(&role, &verified); err != nil {
		t.Fatal(err)
	}
	if role != "member" || !verified {
		t.Fatal(fmt.Sprintf("unexpected user state: role=%s verified=%v", role, verified))
	}
}
