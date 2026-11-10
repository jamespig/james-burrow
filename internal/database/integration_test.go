package database

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
)

func TestIntegrationMigrationAndConstraints(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("set TEST_DATABASE_URL to a disposable test database")
	}
	db, err := sql.Open("pgx", url)
	if err != nil {
		t.Fatal("invalid test database config")
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	schema := "jam7_test_" + hex.EncodeToString(b)
	if _, err = db.Exec("CREATE SCHEMA " + schema); err != nil {
		t.Fatalf("create isolated schema: %v", err)
	}
	defer func() {
		if _, err := db.Exec("DROP SCHEMA " + schema + " CASCADE"); err != nil {
			t.Errorf("cleanup test schema %s: %v", schema, err)
		}
	}()
	if _, err = db.Exec("SET search_path TO " + schema); err != nil {
		t.Fatal(err)
	}
	if err = goose.SetDialect("postgres"); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join("..", "..", "migrations")
	if err = goose.Up(db, dir); err != nil {
		t.Fatalf("migration: %v", err)
	}
	if err = goose.Up(db, dir); err != nil {
		t.Fatalf("migration should be repeatable: %v", err)
	}
	good := []string{
		`INSERT INTO users (id,email,display_name) VALUES ('00000000-0000-0000-0000-000000000001','a@example.com','Alice')`,
		`INSERT INTO users (id,email,display_name) VALUES ('00000000-0000-0000-0000-000000000002','b@example.com','Bob')`,
		`INSERT INTO google_identities (user_id,subject) VALUES ('00000000-0000-0000-0000-000000000001','google-1')`,
		`INSERT INTO sessions (id,user_id,expires_at) VALUES ('00000000-0000-0000-0000-000000000003','00000000-0000-0000-0000-000000000001',now()+interval '7 days')`,
		`INSERT INTO refresh_tokens (id,session_id,token_hash) VALUES ('00000000-0000-0000-0000-000000000004','00000000-0000-0000-0000-000000000003','hash-one')`,
		`INSERT INTO email_tokens (id,user_id,purpose,token_hash,expires_at) VALUES ('00000000-0000-0000-0000-000000000006','00000000-0000-0000-0000-000000000001','verify_email','email-one',now()+interval '1 hour')`,
	}
	for _, q := range good {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("setup failed: %v", err)
		}
	}
	bad := map[string]string{
		"duplicate email":          `INSERT INTO users (id,email,display_name) VALUES ('00000000-0000-0000-0000-000000000009','a@example.com','Eve')`,
		"email not normalized":     `INSERT INTO users (id,email,display_name) VALUES ('00000000-0000-0000-0000-000000000009','A@example.com','Eve')`,
		"empty display name":       `INSERT INTO users (id,email,display_name) VALUES ('00000000-0000-0000-0000-000000000009','e@example.com',' ')`,
		"invalid role":             `UPDATE users SET role='root'`,
		"invalid status":           `UPDATE users SET status='unknown'`,
		"duplicate google":         `INSERT INTO google_identities (user_id,subject) VALUES ('00000000-0000-0000-0000-000000000002','google-1')`,
		"missing parent":           `INSERT INTO password_credentials (user_id,password_hash) VALUES ('00000000-0000-0000-0000-000000000099','hash')`,
		"duplicate unused refresh": `INSERT INTO refresh_tokens (id,session_id,token_hash) VALUES ('00000000-0000-0000-0000-000000000005','00000000-0000-0000-0000-000000000003','hash-two')`,
		"duplicate pending email":  `INSERT INTO email_tokens (id,user_id,purpose,token_hash,expires_at) VALUES ('00000000-0000-0000-0000-000000000007','00000000-0000-0000-0000-000000000001','verify_email','email-two',now()+interval '1 hour')`,
		"invalid purpose":          `INSERT INTO email_tokens (id,user_id,purpose,token_hash,expires_at) VALUES ('00000000-0000-0000-0000-000000000007','00000000-0000-0000-0000-000000000001','wrong','email-three',now()+interval '1 hour')`,
		"invalid expiry":           `INSERT INTO sessions (id,user_id,expires_at) VALUES ('00000000-0000-0000-0000-000000000010','00000000-0000-0000-0000-000000000001',now()-interval '1 second')`,
	}
	for name, q := range bad {
		t.Run(name, func(t *testing.T) {
			_, err := db.Exec(q)
			expected := map[string]string{"duplicate email": "23505", "email not normalized": "23514", "empty display name": "23514", "invalid role": "23514", "invalid status": "23514", "duplicate google": "23505", "missing parent": "23503", "duplicate unused refresh": "23505", "duplicate pending email": "23505", "invalid purpose": "23514", "invalid expiry": "23514"}[name]
			var pgErr *pgconn.PgError
			if !errors.As(err, &pgErr) || pgErr.Code != expected {
				t.Errorf("expected SQLSTATE %s; got %v", expected, err)
			}
		})
	}
	if _, err = db.Exec(`UPDATE email_tokens SET invalidated_at=now() WHERE token_hash='email-one'`); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`INSERT INTO email_tokens (id,user_id,purpose,token_hash,expires_at) VALUES ('00000000-0000-0000-0000-000000000007','00000000-0000-0000-0000-000000000001','verify_email','email-two',now()+interval '1 hour')`); err != nil {
		t.Fatal(fmt.Errorf("replacement email token: %w", err))
	}
}
