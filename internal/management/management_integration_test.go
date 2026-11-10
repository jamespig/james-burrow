package management

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
)

func TestIntegrationManagement(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("set TEST_DATABASE_URL to a disposable test database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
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
	schema := "jam9_test_" + hex.EncodeToString(b)
	if _, err = db.ExecContext(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if _, err := db.Exec("DROP SCHEMA " + schema + " CASCADE"); err != nil {
			t.Errorf("drop isolated schema: %v", err)
		}
	}()
	if _, err = db.ExecContext(ctx, "SET search_path TO "+schema); err != nil {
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
	store := New(pool)
	changed, err := store.AddEmail(ctx, "  Tester+Tag@Example.COM ")
	if err != nil || !changed {
		t.Fatalf("add: %v %v", changed, err)
	}
	changed, err = store.AddEmail(ctx, "tester+tag@example.com")
	if err != nil || changed {
		t.Fatalf("idempotent add: %v %v", changed, err)
	}
	emails, err := store.ListEmails(ctx)
	if err != nil || len(emails) != 1 || emails[0] != "tester+tag@example.com" {
		t.Fatalf("list: %v %v", emails, err)
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := RequireRegistration(ctx, tx, "TESTER+TAG@example.com"); err != nil {
		t.Fatal(err)
	}
	if err := RequireRegistration(ctx, tx, "no@example.com"); !errors.Is(err, ErrNotAllowed) {
		t.Fatalf("missing email: %v", err)
	}
	type removeResult struct {
		changed bool
		err     error
	}
	removal := make(chan removeResult, 1)
	go func() {
		changed, err := store.RemoveEmail(ctx, "tester+tag@example.com")
		removal <- removeResult{changed, err}
	}()
	select {
	case result := <-removal:
		t.Fatalf("allowlist removal completed while registration held row lock: %+v", result)
	case <-time.After(200 * time.Millisecond):
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	result := <-removal
	if result.err != nil || !result.changed {
		t.Fatalf("remove after registration transaction: %+v", result)
	}
	if _, err := store.AddEmail(ctx, "tester+tag@example.com"); err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, `INSERT INTO users (id,email,display_name) VALUES ('00000000-0000-0000-0000-000000000001','tester+tag@example.com','Tester'), ('00000000-0000-0000-0000-000000000002','second@example.com','Second')`); err != nil {
		t.Fatal(err)
	}
	var role, status string
	if err = pool.QueryRow(ctx, `SELECT role,status FROM users WHERE email=$1`, emails[0]).Scan(&role, &status); err != nil || role != "member" || status != "active" {
		t.Fatalf("default role: %s %s %v", role, status, err)
	}
	changed, err = store.RemoveEmail(ctx, emails[0])
	if err != nil || !changed {
		t.Fatalf("remove: %v %v", changed, err)
	}
	if err = pool.QueryRow(ctx, `SELECT role,status FROM users WHERE email=$1`, emails[0]).Scan(&role, &status); err != nil || role != "member" || status != "active" {
		t.Fatalf("user changed after allowlist removal: %s %s %v", role, status, err)
	}
	tx, err = pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err = RequireRegistration(ctx, tx, emails[0]); !errors.Is(err, ErrNotAllowed) {
		t.Fatalf("removed email: %v", err)
	}
	_ = tx.Rollback(ctx)
	if _, err = store.SetRole(ctx, emails[0], "admin"); err != nil {
		t.Fatal(err)
	}
	if _, err = store.SetRole(ctx, emails[0], "member"); !errors.Is(err, ErrLastAdmin) {
		t.Fatalf("last admin: %v", err)
	}
	if _, err = store.SetRole(ctx, "missing@example.com", "admin"); !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("missing user: %v", err)
	}
	if _, err = store.SetRole(ctx, "second@example.com", "admin"); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for _, email := range []string{emails[0], "second@example.com"} {
		wg.Add(1)
		go func(email string) { defer wg.Done(); _, err := store.SetRole(ctx, email, "member"); errs <- err }(email)
	}
	wg.Wait()
	close(errs)
	success, blocked := 0, 0
	for err := range errs {
		if err == nil {
			success++
		} else if errors.Is(err, ErrLastAdmin) {
			blocked++
		} else {
			t.Fatalf("demotion: %v", err)
		}
	}
	if success != 1 || blocked != 1 {
		t.Fatalf("concurrent demotions: success=%d blocked=%d", success, blocked)
	}
}
