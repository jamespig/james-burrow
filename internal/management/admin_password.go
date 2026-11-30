package management

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jamespig/james-burrow/internal/identity"
	"github.com/jamespig/james-burrow/internal/password"
)

var ErrAdminExists = errors.New("an administrator already exists")
var ErrEmailExists = errors.New("email already belongs to a member")
var ErrSamePassword = errors.New("new password must differ from the current password")
var ErrRecoveryTarget = errors.New("target must be an active administrator with a password credential")

func newID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	b[6] = (b[6] & 15) | 64
	b[8] = (b[8] & 63) | 128
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:]), nil
}

// BootstrapAdmin shares SetRole's advisory lock, serializing administrator creation and promotion.
func (s *Store) BootstrapAdmin(ctx context.Context, email, secret string) error {
	email, err := identity.NormalizeEmail(email)
	if err != nil {
		return err
	}
	hash, err := password.Hash(secret)
	if err != nil {
		return err
	}
	id, err := newID()
	if err != nil {
		return err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(1239149878,9)`); err != nil {
		return err
	}
	var exists bool
	if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM users WHERE role='admin')`).Scan(&exists); err != nil {
		return err
	}
	if exists {
		return ErrAdminExists
	}
	var created string
	err = tx.QueryRow(ctx, `INSERT INTO users(id,email,display_name,email_verified_at,role) VALUES($1,$2,'Administrator',now(),'admin') ON CONFLICT(email) DO NOTHING RETURNING id::text`, id, email).Scan(&created)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrEmailExists
	}
	if err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `INSERT INTO password_credentials(user_id,password_hash) VALUES($1,$2)`, created, hash); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// RecoverAdmin locks user and credential before changing credentials and revoking sessions.
// Login uses the same rows; future refresh must lock the user before the session.
func (s *Store) RecoverAdmin(ctx context.Context, email, secret string) error {
	email, err := identity.NormalizeEmail(email)
	if err != nil {
		return err
	}
	hash, err := password.Hash(secret)
	if err != nil {
		return err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var id, currentHash string
	err = tx.QueryRow(ctx, `SELECT u.id::text,p.password_hash FROM users u JOIN password_credentials p ON p.user_id=u.id WHERE u.email=$1 AND u.role='admin' AND u.status='active' FOR UPDATE OF u,p`, email).Scan(&id, &currentHash)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrRecoveryTarget
	}
	if err != nil {
		return err
	}
	if password.Verify(secret, currentHash) {
		return ErrSamePassword
	}
	if _, err = tx.Exec(ctx, `UPDATE password_credentials SET password_hash=$2,updated_at=now() WHERE user_id=$1`, id, hash); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `UPDATE sessions SET revoked_at=now() WHERE user_id=$1 AND revoked_at IS NULL`, id); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `UPDATE email_tokens SET invalidated_at=now() WHERE user_id=$1 AND purpose='reset_password' AND used_at IS NULL AND invalidated_at IS NULL`, id); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
