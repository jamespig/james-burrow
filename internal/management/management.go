// Package management implements restricted, database-backed account administration.
package management

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jamespig/james-burrow/internal/identity"
)

var (
	ErrNotAllowed   = errors.New("email is not on the registration allowlist")
	ErrUserNotFound = errors.New("user not found")
	ErrLastAdmin    = errors.New("cannot demote the last active administrator")
)

type Store struct{ pool *pgxpool.Pool }

func New(pool *pgxpool.Pool) *Store { return &Store{pool: pool} }

// RequireRegistration locks an allowed email until tx completes. Registration must
// insert its user in the same transaction so removal cannot race the check.
func RequireRegistration(ctx context.Context, tx pgx.Tx, email string) error {
	email, err := identity.NormalizeEmail(email)
	if err != nil {
		return err
	}
	var found string
	err = tx.QueryRow(ctx, `SELECT email FROM registration_allowlist WHERE email=$1 FOR KEY SHARE`, email).Scan(&found)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotAllowed
	}
	if err != nil {
		return fmt.Errorf("check registration eligibility: %w", err)
	}
	return nil
}

func (s *Store) AddEmail(ctx context.Context, email string) (bool, error) {
	email, err := identity.NormalizeEmail(email)
	if err != nil {
		return false, err
	}
	result, err := s.pool.Exec(ctx, `INSERT INTO registration_allowlist (email) VALUES ($1) ON CONFLICT DO NOTHING`, email)
	if err != nil {
		return false, fmt.Errorf("add to allowlist: %w", err)
	}
	return result.RowsAffected() == 1, nil
}
func (s *Store) RemoveEmail(ctx context.Context, email string) (bool, error) {
	email, err := identity.NormalizeEmail(email)
	if err != nil {
		return false, err
	}
	result, err := s.pool.Exec(ctx, `DELETE FROM registration_allowlist WHERE email=$1`, email)
	if err != nil {
		return false, fmt.Errorf("remove from allowlist: %w", err)
	}
	return result.RowsAffected() == 1, nil
}
func (s *Store) ListEmails(ctx context.Context) ([]string, error) {
	rows, err := s.pool.Query(ctx, `SELECT email FROM registration_allowlist ORDER BY email`)
	if err != nil {
		return nil, fmt.Errorf("list allowlist: %w", err)
	}
	defer rows.Close()
	var emails []string
	for rows.Next() {
		var email string
		if err := rows.Scan(&email); err != nil {
			return nil, err
		}
		emails = append(emails, email)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return emails, nil
}

// SetRole serializes changes made through this command so concurrent demotions
// cannot remove the last active administrator. Other writers must use this lock.
func (s *Store) SetRole(ctx context.Context, email, role string) (bool, error) {
	email, err := identity.NormalizeEmail(email)
	if err != nil {
		return false, err
	}
	if role != "admin" && role != "member" {
		return false, errors.New("role must be admin or member")
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("begin role update: %w", err)
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(1239149878, 9)`); err != nil {
		return false, fmt.Errorf("lock role update: %w", err)
	}
	var current, status string
	err = tx.QueryRow(ctx, `SELECT role,status FROM users WHERE email=$1 FOR UPDATE`, email).Scan(&current, &status)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, ErrUserNotFound
	}
	if err != nil {
		return false, fmt.Errorf("find user: %w", err)
	}
	if current == role {
		if err = tx.Commit(ctx); err != nil {
			return false, err
		}
		return false, nil
	}
	if current == "admin" && status == "active" && role == "member" {
		var count int
		if err = tx.QueryRow(ctx, `SELECT count(*) FROM users WHERE role='admin' AND status='active'`).Scan(&count); err != nil {
			return false, err
		}
		if count <= 1 {
			return false, ErrLastAdmin
		}
	}
	if _, err = tx.Exec(ctx, `UPDATE users SET role=$1, updated_at=now() WHERE email=$2`, role, email); err != nil {
		return false, fmt.Errorf("update role: %w", err)
	}
	if err = tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("commit role update: %w", err)
	}
	return true, nil
}
