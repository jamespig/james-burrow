package registration

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"
)

// CleanupExpiredBatch deletes at most limit expired pending registrations. Rows
// being refreshed or verified are skipped and can be picked up by a later run.
func CleanupExpiredBatch(ctx context.Context, pool *pgxpool.Pool, limit int) (int64, error) {
	if limit <= 0 || limit > 1000 {
		return 0, ErrInvalidInput
	}
	result, err := pool.Exec(ctx, `WITH expired AS (
		SELECT email FROM pending_registrations
		WHERE expires_at <= statement_timestamp()
		ORDER BY expires_at, email
		LIMIT $1 FOR UPDATE SKIP LOCKED
	)
	DELETE FROM pending_registrations p USING expired e WHERE p.email = e.email`, limit)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected(), nil
}
