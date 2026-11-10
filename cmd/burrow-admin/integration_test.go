package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
)

func TestIntegrationAdminCommands(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("set TEST_DATABASE_URL to a disposable test database")
	}
	ctx := context.Background()
	db, err := sql.Open("pgx", url)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	b := make([]byte, 8)
	if _, err = rand.Read(b); err != nil {
		t.Fatal(err)
	}
	schema := "jam9_cli_" + hex.EncodeToString(b)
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
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatal("invalid test database URL")
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var out bytes.Buffer
	for _, args := range [][]string{{"allowlist", "add", " TEST@EXAMPLE.COM "}, {"allowlist", "list"}, {"allowlist", "remove", "test@example.com"}} {
		if err = execute(ctx, pool, args, &out); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
	}
	if !strings.Contains(out.String(), "test@example.com\n") {
		t.Fatalf("missing normalized email in output: %s", out.String())
	}
	if _, err = pool.Exec(ctx, `INSERT INTO users (id,email,display_name) VALUES ('00000000-0000-0000-0000-000000000001','test@example.com','Test')`); err != nil {
		t.Fatal(err)
	}
	if err = execute(ctx, pool, []string{"role", "set", "test@example.com", "admin"}, &out); err != nil {
		t.Fatal(err)
	}
	var role string
	if err = pool.QueryRow(ctx, `SELECT role FROM users WHERE email='test@example.com'`).Scan(&role); err != nil || role != "admin" {
		t.Fatalf("role=%s err=%v", role, err)
	}
}
