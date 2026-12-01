package auth

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

func refreshHash(raw string) (string, error) {
	if len(raw) != 43 {
		return "", ErrUnauthorized
	}
	b, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil || len(b) != 32 {
		return "", ErrUnauthorized
	}
	h := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(h[:]), nil
}

// Refresh locks user, session, and token in that order, shared with password recovery.
// A previously consumed token revokes the whole session even if concurrently reused.
func (s *Service) Refresh(ctx context.Context, raw string) (Result, error) {
	var out Result
	hash, err := refreshHash(raw)
	if err != nil {
		return out, err
	}
	var userID, sessionID string
	err = s.Pool.QueryRow(ctx, `SELECT s.user_id::text,s.id::text FROM refresh_tokens r JOIN sessions s ON s.id=r.session_id WHERE r.token_hash=$1`, hash).Scan(&userID, &sessionID)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, ErrUnauthorized
	}
	if err != nil {
		return out, err
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return out, err
	}
	defer tx.Rollback(ctx)
	var active bool
	err = tx.QueryRow(ctx, `SELECT status='active' AND email_verified_at IS NOT NULL FROM users WHERE id=$1 FOR UPDATE`, userID).Scan(&active)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, ErrUnauthorized
	}
	if err != nil {
		return out, err
	}
	var expires time.Time
	var valid bool
	err = tx.QueryRow(ctx, `SELECT expires_at, revoked_at IS NULL AND expires_at>clock_timestamp() FROM sessions WHERE id=$1 AND user_id=$2 FOR UPDATE`, sessionID, userID).Scan(&expires, &valid)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, ErrUnauthorized
	}
	if err != nil {
		return out, err
	}
	var used bool
	err = tx.QueryRow(ctx, `SELECT used_at IS NOT NULL FROM refresh_tokens WHERE token_hash=$1 AND session_id=$2 FOR UPDATE`, hash, sessionID).Scan(&used)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, ErrUnauthorized
	}
	if err != nil {
		return out, err
	}
	if used {
		if _, err = tx.Exec(ctx, `UPDATE sessions SET revoked_at=COALESCE(revoked_at,clock_timestamp()) WHERE id=$1`, sessionID); err != nil {
			return out, err
		}
		if err = tx.Commit(ctx); err != nil {
			return out, err
		}
		return out, ErrUnauthorized
	}
	if !active || !valid {
		return out, ErrUnauthorized
	}
	rb, err := random(32)
	if err != nil {
		return out, err
	}
	next := base64.RawURLEncoding.EncodeToString(rb)
	nextHash, _ := refreshHash(next)
	id, err := uuid()
	if err != nil {
		return out, err
	}
	if _, err = tx.Exec(ctx, `UPDATE refresh_tokens SET used_at=clock_timestamp() WHERE token_hash=$1`, hash); err != nil {
		return out, err
	}
	if _, err = tx.Exec(ctx, `INSERT INTO refresh_tokens(id,session_id,token_hash) VALUES($1,$2,$3)`, id, sessionID, nextHash); err != nil {
		return out, err
	}
	var now time.Time
	if err = tx.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&now); err != nil {
		return out, err
	}
	if !now.Before(expires) {
		return out, ErrUnauthorized
	}
	access, err := s.Keys.Sign(userID, sessionID, now)
	if err != nil {
		return out, err
	}
	if err = tx.Commit(ctx); err != nil {
		return out, err
	}
	return Result{access, next, "Bearer", 900, expires}, nil
}

// Logout requires the current refresh token and revokes one or all sessions.
func (s *Service) Logout(ctx context.Context, raw string, all bool) error {
	hash, err := refreshHash(raw)
	if err != nil {
		return ErrUnauthorized
	}
	var userID, sessionID string
	err = s.Pool.QueryRow(ctx, `SELECT s.user_id::text,s.id::text FROM refresh_tokens r JOIN sessions s ON s.id=r.session_id WHERE r.token_hash=$1`, hash).Scan(&userID, &sessionID)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrUnauthorized
	}
	if err != nil {
		return err
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var id string
	err = tx.QueryRow(ctx, `SELECT id::text FROM users WHERE id=$1 FOR UPDATE`, userID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrUnauthorized
	}
	if err != nil {
		return err
	}

	var valid bool
	err = tx.QueryRow(ctx, `SELECT s.revoked_at IS NULL AND s.expires_at>clock_timestamp() AND r.used_at IS NULL FROM sessions s JOIN refresh_tokens r ON r.session_id=s.id WHERE s.id=$1 AND r.token_hash=$2 FOR UPDATE OF s,r`, sessionID, hash).Scan(&valid)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrUnauthorized
	}
	if err != nil {
		return err
	}
	if !valid {
		return ErrUnauthorized
	}
	if all {
		_, err = tx.Exec(ctx, `UPDATE sessions SET revoked_at=COALESCE(revoked_at,clock_timestamp()) WHERE user_id=$1`, userID)
	} else {
		_, err = tx.Exec(ctx, `UPDATE sessions SET revoked_at=COALESCE(revoked_at,clock_timestamp()) WHERE id=$1 AND user_id=$2`, sessionID, userID)
	}
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}
