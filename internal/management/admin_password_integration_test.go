package management

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/jamespig/james-burrow/internal/auth"
	"github.com/pressly/goose/v3"
)

func TestIntegrationAdminRecovery(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set TEST_DATABASE_URL")
	}
	ctx := context.Background()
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
	schema := "jam13_" + hex.EncodeToString(b)
	if _, err = db.Exec(`CREATE SCHEMA ` + schema); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if _, err := db.Exec(`DROP SCHEMA ` + schema + ` CASCADE`); err != nil {
			t.Error("schema cleanup failed")
		}
	}()
	if _, err = db.Exec(`SET search_path TO ` + schema); err != nil {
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
		t.Fatal("invalid test config")
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	store := New(pool)
	const oldPassword = "original-test-password"
	const newPassword = "replacement-test-password"
	// An existing member email must not be overwritten by bootstrap.
	_, err = pool.Exec(ctx, `INSERT INTO users(id,email,display_name) VALUES ('00000000-0000-4000-8000-000000000001','member@example.test','Member')`)
	if err != nil {
		t.Fatal(err)
	}
	if err = store.BootstrapAdmin(ctx, "member@example.test", oldPassword); !errors.Is(err, ErrEmailExists) {
		t.Fatal("existing email accepted")
	}
	// A credential insertion failure rolls back the newly created user.
	if _, err = pool.Exec(ctx, `ALTER TABLE password_credentials ADD CONSTRAINT reject_insert CHECK (false) NOT VALID`); err != nil {
		t.Fatal(err)
	}
	if err = store.BootstrapAdmin(ctx, "rollback@example.test", oldPassword); err == nil {
		t.Fatal("expected bootstrap failure")
	}
	var count int
	if err = pool.QueryRow(ctx, `SELECT count(*) FROM users WHERE email='rollback@example.test'`).Scan(&count); err != nil || count != 0 {
		t.Fatal("partial bootstrap survived")
	}
	if _, err = pool.Exec(ctx, `ALTER TABLE password_credentials DROP CONSTRAINT reject_insert`); err != nil {
		t.Fatal(err)
	}
	// Concurrent initializers using different emails may create only one admin.
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for _, email := range []string{"one@example.test", "two@example.test"} {
		wg.Add(1)
		go func(email string) { defer wg.Done(); results <- store.BootstrapAdmin(ctx, email, oldPassword) }(email)
	}
	wg.Wait()
	close(results)
	ok, existing := 0, 0
	for err := range results {
		if err == nil {
			ok++
		} else if errors.Is(err, ErrAdminExists) {
			existing++
		} else {
			t.Fatal("unexpected bootstrap failure")
		}
	}
	if ok != 1 || existing != 1 {
		t.Fatal("bootstrap did not serialize")
	}
	var email string
	var verified bool
	if err = pool.QueryRow(ctx, `SELECT email,email_verified_at IS NOT NULL FROM users WHERE role='admin'`).Scan(&email, &verified); err != nil || !verified {
		t.Fatal("admin not verified")
	}
	key := base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat("t", 32)))
	keys, _ := auth.NewKeys("test", key, "", "")
	svc := auth.Service{Pool: pool, Keys: keys}
	session, err := svc.Login(ctx, email, oldPassword)
	if err != nil {
		t.Fatal("bootstrap login failed")
	}
	_, err = pool.Exec(ctx, `INSERT INTO email_tokens(id,user_id,purpose,token_hash,expires_at) SELECT '00000000-0000-4000-8000-000000000004',id,'reset_password','test-hash',now()+interval '1 hour' FROM users WHERE email=$1`, email)
	if err != nil {
		t.Fatal(err)
	}
	if err = store.RecoverAdmin(ctx, "member@example.test", newPassword); !errors.Is(err, ErrRecoveryTarget) {
		t.Fatal("member recovery accepted")
	}
	if err = store.RecoverAdmin(ctx, "missing@example.test", newPassword); !errors.Is(err, ErrRecoveryTarget) {
		t.Fatal("missing recovery accepted")
	}
	if err = store.RecoverAdmin(ctx, email, oldPassword); !errors.Is(err, ErrSamePassword) {
		t.Fatal("unchanged password accepted")
	}
	// A failed credential update must leave both password and session intact.
	if _, err = pool.Exec(ctx, `ALTER TABLE password_credentials ADD CONSTRAINT reject_update CHECK (false) NOT VALID`); err != nil {
		t.Fatal(err)
	}
	if err = store.RecoverAdmin(ctx, email, newPassword); err == nil {
		t.Fatal("expected recovery failure")
	}
	if _, err = svc.Authenticate(ctx, session.AccessToken); err != nil {
		t.Fatal("rollback revoked session")
	}
	if _, err = svc.Login(ctx, email, oldPassword); err != nil {
		t.Fatal("rollback changed password")
	}
	if _, err = pool.Exec(ctx, `ALTER TABLE password_credentials DROP CONSTRAINT reject_update`); err != nil {
		t.Fatal(err)
	}

	// Force recovery to queue first while a login has read the old hash and waits for its row lock.
	blocker, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Rollback(ctx)
	if _, err = blocker.Exec(ctx, `SELECT u.id FROM users u JOIN password_credentials p ON p.user_id=u.id WHERE u.email=$1 FOR UPDATE OF u,p`, email); err != nil {
		t.Fatal(err)
	}
	waitForBlocked := func(pattern string) {
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			var n int
			err := pool.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity WHERE datname=current_database() AND pid<>pg_backend_pid() AND wait_event_type='Lock' AND query LIKE $1`, pattern).Scan(&n)
			if err != nil {
				t.Fatal("cannot inspect lock wait")
			}
			if n > 0 {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("expected transaction did not reach lock")
	}
	recoveryDone := make(chan error, 1)
	go func() { recoveryDone <- store.RecoverAdmin(ctx, email, newPassword) }()
	waitForBlocked("%SELECT u.id::text,p.password_hash FROM users u JOIN password_credentials%FOR UPDATE OF u,p%")
	loginDone := make(chan error, 1)
	go func() { _, err := svc.Login(ctx, email, oldPassword); loginDone <- err }()
	waitForBlocked("%SELECT p.password_hash%FOR UPDATE OF u,p%")
	if err = blocker.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if err = <-recoveryDone; err != nil {
		t.Fatal("queued recovery failed")
	}
	if err = <-loginDone; !errors.Is(err, auth.ErrCredentials) {
		t.Fatal("stale login was not rejected")
	}
	// Restore the starting password for the independent race test below.
	if err = store.RecoverAdmin(ctx, email, oldPassword); err != nil {
		t.Fatal("test setup failed")
	}
	// Race login and recovery; any session created with old credentials must be revoked.
	var loginErr, recoveryErr error
	var raced auth.Result
	wg.Add(2)
	go func() { defer wg.Done(); raced, loginErr = svc.Login(ctx, email, oldPassword) }()
	go func() { defer wg.Done(); recoveryErr = store.RecoverAdmin(ctx, email, newPassword) }()
	wg.Wait()
	if recoveryErr != nil {
		t.Fatal("recovery failed")
	}
	if loginErr != nil && !errors.Is(loginErr, auth.ErrCredentials) {
		t.Fatal("unexpected login failure")
	}
	if loginErr == nil {
		if _, err = svc.Authenticate(ctx, raced.AccessToken); !errors.Is(err, auth.ErrUnauthorized) {
			t.Fatal("raced session survived")
		}
	}
	if _, err = svc.Authenticate(ctx, session.AccessToken); !errors.Is(err, auth.ErrUnauthorized) {
		t.Fatal("old session survived")
	}
	if _, err = svc.Login(ctx, email, oldPassword); !errors.Is(err, auth.ErrCredentials) {
		t.Fatal("old password accepted")
	}
	if _, err = svc.Login(ctx, email, newPassword); err != nil {
		t.Fatal("new password rejected")
	}
	var invalidated bool
	if err = pool.QueryRow(ctx, `SELECT invalidated_at IS NOT NULL FROM email_tokens WHERE token_hash='test-hash'`).Scan(&invalidated); err != nil || !invalidated {
		t.Fatal("reset credential survived")
	}
	if _, err = pool.Exec(ctx, `INSERT INTO users(id,email,display_name,role,email_verified_at) VALUES ('00000000-0000-4000-8000-000000000005','no-password@example.test','Admin','admin',now())`); err != nil {
		t.Fatal(err)
	}
	if err = store.RecoverAdmin(ctx, "no-password@example.test", oldPassword); !errors.Is(err, ErrRecoveryTarget) {
		t.Fatal("missing credential accepted")
	}
	if _, err = pool.Exec(ctx, `UPDATE users SET status='disabled' WHERE email=$1`, email); err != nil {
		t.Fatal(err)
	}
	if err = store.RecoverAdmin(ctx, email, oldPassword); !errors.Is(err, ErrRecoveryTarget) {
		t.Fatal("disabled admin recovered")
	}
	if _, err = pool.Exec(ctx, `UPDATE users SET status='disabled' WHERE email='no-password@example.test'`); err != nil {
		t.Fatal(err)
	}
	if err = store.BootstrapAdmin(ctx, "third@example.test", oldPassword); !errors.Is(err, ErrAdminExists) {
		t.Fatal("disabled admin ignored")
	}
}
