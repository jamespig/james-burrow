// Package registration implements email registration and verification.
package registration

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jamespig/james-burrow/internal/identity"
	"github.com/jamespig/james-burrow/internal/management"
	"golang.org/x/crypto/argon2"
)

var ErrInvalidToken = errors.New("invalid or expired verification token")
var ErrInvalidInput = errors.New("invalid registration input")
var ErrMailDelivery = errors.New("verification delivery failed")

type Mailer interface {
	SendVerification(context.Context, string, string) error
}
type Service struct {
	pool   *pgxpool.Pool
	mailer Mailer
}

func New(pool *pgxpool.Pool, mailer Mailer) *Service { return &Service{pool: pool, mailer: mailer} }

func randomString(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}
func randomUUID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:]), nil
}
func hashToken(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}
func hashPassword(password string) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	h := argon2.IDKey([]byte(password), salt, 2, 19*1024, 1, 32)
	return fmt.Sprintf("$argon2id$v=19$m=19456,t=2,p=1$%s$%s", base64.RawStdEncoding.EncodeToString(salt), base64.RawStdEncoding.EncodeToString(h)), nil
}

// Register requests a one-time registration link without creating credentials.
func (s *Service) Register(ctx context.Context, email string) error {
	email, err := identity.NormalizeEmail(email)
	if err != nil {
		return ErrInvalidInput
	}
	token, err := randomString(32)
	if err != nil {
		return err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err = management.RequireRegistration(ctx, tx, email); errors.Is(err, management.ErrNotAllowed) {
		return nil
	} else if err != nil {
		return err
	}
	var unavailable bool
	if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM users WHERE email=$1)`, email).Scan(&unavailable); err != nil {
		return err
	}
	if unavailable {
		return nil
	}
	// A single row per email bounds storage and serializes concurrent requests.
	result, err := tx.Exec(ctx, `INSERT INTO pending_registrations(email,token_hash,expires_at) VALUES($1,$2,now()+interval '24 hours') ON CONFLICT(email) DO UPDATE SET token_hash=EXCLUDED.token_hash,created_at=now(),expires_at=EXCLUDED.expires_at WHERE pending_registrations.created_at <= now()-interval '5 minutes'`, email, hashToken(token))
	if err != nil {
		return err
	}
	if result.RowsAffected() == 0 {
		return nil
	}
	if err = tx.Commit(ctx); err != nil {
		return err
	}
	if err = s.mailer.SendVerification(ctx, email, token); err != nil {
		return ErrMailDelivery
	}
	return nil
}

// Resend shares registration's cooldown and atomically replaces the previous link.
func (s *Service) Resend(ctx context.Context, email string) error { return s.Register(ctx, email) }

// Complete consumes the email link and creates credentials in the same transaction.
func (s *Service) Complete(ctx context.Context, token, password, name string) error {
	name = strings.TrimSpace(name)
	if !utf8.ValidString(password) || len(password) < 12 || len(password) > 1024 || !utf8.ValidString(name) || name == "" || utf8.RuneCountInString(name) > 100 {
		return ErrInvalidInput
	}
	if len(token) != 43 {
		return ErrInvalidToken
	}
	if _, err := base64.RawURLEncoding.DecodeString(token); err != nil {
		return ErrInvalidToken
	}
	hash, err := hashPassword(password)
	if err != nil {
		return err
	}
	id, err := randomUUID()
	if err != nil {
		return err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	// Read email first, then lock allowlist before pending row, matching Register.
	var email string
	err = tx.QueryRow(ctx, `SELECT email FROM pending_registrations WHERE token_hash=$1`, hashToken(token)).Scan(&email)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrInvalidToken
	}
	if err != nil {
		return err
	}
	if err = management.RequireRegistration(ctx, tx, email); errors.Is(err, management.ErrNotAllowed) {
		return ErrInvalidToken
	} else if err != nil {
		return err
	}
	var valid bool
	err = tx.QueryRow(ctx, `SELECT expires_at>now() FROM pending_registrations WHERE email=$1 AND token_hash=$2 FOR UPDATE`, email, hashToken(token)).Scan(&valid)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrInvalidToken
	}
	if err != nil {
		return err
	}
	if !valid {
		return ErrInvalidToken
	}
	// Existing accounts are never merged or modified by a registration link.
	var userID string
	err = tx.QueryRow(ctx, `INSERT INTO users(id,email,display_name,email_verified_at) VALUES($1,$2,$3,now()) ON CONFLICT(email) DO NOTHING RETURNING id`, id, email, name).Scan(&userID)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrInvalidToken
	}
	if err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `INSERT INTO password_credentials(user_id,password_hash) VALUES($1,$2)`, userID, hash); err != nil {
		return err
	}

	if _, err = tx.Exec(ctx, `DELETE FROM pending_registrations WHERE email=$1`, email); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
