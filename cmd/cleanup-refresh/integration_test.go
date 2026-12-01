package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
)

func TestIntegrationCleanupRefreshCommand(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set TEST_DATABASE_URL")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal("invalid test database")
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	b := make([]byte, 8)
	if _, err = rand.Read(b); err != nil {
		t.Fatal(err)
	}
	schema := "jam12_cleanup_" + hex.EncodeToString(b)
	if _, err = db.Exec(`CREATE SCHEMA ` + schema); err != nil {
		t.Fatal("create schema failed")
	}
	defer func() {
		if _, err := db.Exec(`DROP SCHEMA ` + schema + ` CASCADE`); err != nil {
			t.Error("cleanup schema failed")
		}
	}()
	if _, err = db.Exec(`SET search_path TO ` + schema); err != nil {
		t.Fatal("set schema failed")
	}
	if err = goose.SetDialect("postgres"); err != nil {
		t.Fatal(err)
	}
	if err = goose.Up(db, filepath.Join("..", "..", "migrations")); err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`INSERT INTO users(id,email,display_name) VALUES ('00000000-0000-4000-8000-000000000001','cleanup@example.test','Test');
 INSERT INTO sessions(id,user_id,created_at,expires_at) VALUES ('00000000-0000-4000-8000-000000000002','00000000-0000-4000-8000-000000000001',now()-interval '8 days',now()-interval '1 day'),('00000000-0000-4000-8000-000000000003','00000000-0000-4000-8000-000000000001',now(),now()+interval '1 day');
 INSERT INTO refresh_tokens(id,session_id,token_hash,used_at) SELECT md5(i::text)::uuid,'00000000-0000-4000-8000-000000000002',md5(i::text),now() FROM generate_series(1,501) i;
 INSERT INTO refresh_tokens(id,session_id,token_hash,used_at) VALUES ('00000000-0000-4000-8000-000000000004','00000000-0000-4000-8000-000000000003','active-hash',now())`)
	if err != nil {
		t.Fatal("test data setup failed")
	}
	parsed, err := url.Parse(dsn)
	if err != nil {
		t.Fatal("invalid test database")
	}
	query := parsed.Query()
	query.Set("search_path", schema)
	parsed.RawQuery = query.Encode()
	// A pre-existing DATABASE_URL must never override the isolated test target.
	t.Setenv("DATABASE_URL", "postgres://invalid.invalid/not-a-test-database")
	cmd := exec.CommandContext(context.Background(), "go", "run", ".")
	for _, item := range os.Environ() {
		if !strings.HasPrefix(item, "DATABASE_URL=") {
			cmd.Env = append(cmd.Env, item)
		}
	}
	cmd.Env = append(cmd.Env, "DATABASE_URL="+parsed.String())
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatal("cleanup command failed")
	}
	if !strings.Contains(string(out), "Expired refresh token records removed: 501") {
		t.Fatal("wrong cleanup count")
	}
	var expired, active int
	if err = db.QueryRow(`SELECT count(*) FROM refresh_tokens WHERE token_hash <> 'active-hash'`).Scan(&expired); err != nil || expired != 0 {
		t.Fatal("expired records remain")
	}
	if err = db.QueryRow(`SELECT count(*) FROM refresh_tokens WHERE token_hash='active-hash'`).Scan(&active); err != nil || active != 1 {
		t.Fatal("live session record removed")
	}
}
