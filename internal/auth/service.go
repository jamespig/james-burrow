package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jamespig/james-burrow/internal/identity"
)

var ErrCredentials = errors.New("invalid credentials")
var ErrUnauthorized = errors.New("unauthorized")

type Service struct {
	Pool *pgxpool.Pool
	Keys Keys
}
type Result struct {
	AccessToken      string    `json:"access_token"`
	RefreshToken     string    `json:"refresh_token"`
	TokenType        string    `json:"token_type"`
	ExpiresIn        int       `json:"expires_in"`
	SessionExpiresAt time.Time `json:"session_expires_at"`
}

func random(n int) ([]byte, error) { b := make([]byte, n); _, e := rand.Read(b); return b, e }
func uuid() (string, error) {
	b, e := random(16)
	if e != nil {
		return "", e
	}
	b[6] = (b[6] & 15) | 64
	b[8] = (b[8] & 63) | 128
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:]), nil
}
func (s *Service) Login(ctx context.Context, email, password string) (Result, error) {
	var out Result
	normalized, e := identity.NormalizeEmail(email)
	if e != nil {
		normalized = ""
	}
	if !utf8.ValidString(password) || len(password) > 1024 {
		return out, ErrCredentials
	}
	var id, hash, status string
	var verified bool
	e = s.Pool.QueryRow(ctx, `SELECT u.id::text,p.password_hash,u.status,u.email_verified_at IS NOT NULL FROM users u JOIN password_credentials p ON p.user_id=u.id WHERE u.email=$1`, normalized).Scan(&id, &hash, &status, &verified)
	missing := errors.Is(e, pgx.ErrNoRows)
	if e != nil && !missing {
		return out, e
	}
	if missing {
		hash = dummyHash
	}
	valid := verifyPassword(password, hash)
	if missing || !valid || status != "active" || !verified {
		return out, ErrCredentials
	}
	sid, e := uuid()
	if e != nil {
		return out, e
	}
	rid, e := uuid()
	if e != nil {
		return out, e
	}
	rb, e := random(32)
	if e != nil {
		return out, e
	}
	refresh := base64.RawURLEncoding.EncodeToString(rb)
	h := sha256.Sum256([]byte(refresh))
	tx, e := s.Pool.Begin(ctx)
	if e != nil {
		return out, e
	}
	defer tx.Rollback(ctx)
	// Recheck while locking the account and credential against concurrent changes.
	var currentHash string
	var ok bool
	e = tx.QueryRow(ctx, `SELECT p.password_hash, u.status='active' AND u.email_verified_at IS NOT NULL FROM users u JOIN password_credentials p ON p.user_id=u.id WHERE u.id=$1 FOR UPDATE OF u,p`, id).Scan(&currentHash, &ok)
	if errors.Is(e, pgx.ErrNoRows) {
		return out, ErrCredentials
	}
	if e != nil {
		return out, e
	}
	if !ok || currentHash != hash {
		return out, ErrCredentials
	}
	var created, expires time.Time
	e = tx.QueryRow(ctx, `INSERT INTO sessions(id,user_id,expires_at) VALUES($1,$2,now()+interval '168 hours') RETURNING created_at,expires_at`, sid, id).Scan(&created, &expires)
	if e != nil {
		return out, e
	}
	_, e = tx.Exec(ctx, `INSERT INTO refresh_tokens(id,session_id,token_hash) VALUES($1,$2,$3)`, rid, sid, hex.EncodeToString(h[:]))
	if e != nil {
		return out, e
	}
	access, e := s.Keys.Sign(id, sid, created)
	if e != nil {
		return out, e
	}
	if e = tx.Commit(ctx); e != nil {
		return out, e
	}
	return Result{access, refresh, "Bearer", 900, expires}, nil
}

type Principal struct {
	UserID    string
	SessionID string
	Role      string
}

func (s *Service) AuthenticateIdentity(ctx context.Context, raw string) (Principal, error) {
	user, sid, e := s.Keys.Verify(raw)
	if e != nil {
		return Principal{}, ErrUnauthorized
	}
	var userID, sessionID pgtype.UUID
	if userID.Scan(user) != nil || sessionID.Scan(sid) != nil {
		return Principal{}, ErrUnauthorized
	}
	var role string
	e = s.Pool.QueryRow(ctx, `SELECT u.role FROM sessions s JOIN users u ON u.id=s.user_id WHERE s.id=$1 AND u.id=$2 AND s.revoked_at IS NULL AND s.expires_at>now() AND u.status='active' AND u.email_verified_at IS NOT NULL`, sessionID, userID).Scan(&role)
	if errors.Is(e, pgx.ErrNoRows) {
		return Principal{}, ErrUnauthorized
	}
	if e != nil {
		return Principal{}, e
	}
	return Principal{UserID: user, SessionID: sid, Role: role}, nil
}
func (s *Service) Authenticate(ctx context.Context, raw string) (string, error) {
	p, e := s.AuthenticateIdentity(ctx, raw)
	return p.Role, e
}
