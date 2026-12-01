package auth

import (
	"context"
	"errors"
	"github.com/jackc/pgx/v5/pgxpool"
)

// CleanupExpiredRefreshBatch retains all rotation evidence until its fixed session expires.
// The session rows are retained; only token hashes for expired sessions are removed.
func CleanupExpiredRefreshBatch(ctx context.Context, pool *pgxpool.Pool, limit int) (int64, error) {
	if limit <= 0 || limit > 1000 {
		return 0, errors.New("invalid cleanup batch size")
	}
	result, err := pool.Exec(ctx, `WITH expired AS (
 SELECT r.id FROM refresh_tokens r JOIN sessions s ON s.id=r.session_id
 WHERE s.expires_at <= statement_timestamp() ORDER BY s.expires_at,r.id
 LIMIT $1 FOR UPDATE OF r SKIP LOCKED
 ) DELETE FROM refresh_tokens r USING expired e WHERE r.id=e.id`, limit)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected(), nil
}
