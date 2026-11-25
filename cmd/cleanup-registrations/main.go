// cleanup-registrations removes expired registration requests in bounded batches.
package main

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/jamespig/james-burrow/internal/config"
	"github.com/jamespig/james-burrow/internal/database"
	"github.com/jamespig/james-burrow/internal/registration"
)

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	pool, err := database.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	const batchSize = 500
	const maxBatches = 100
	var total int64
	for i := 0; i < maxBatches; i++ {
		n, err := registration.CleanupExpiredBatch(ctx, pool, batchSize)
		if err != nil {
			return fmt.Errorf("cleanup failed after %d deletions: %w", total, err)
		}
		total += n
		if n < batchSize {
			fmt.Printf("Expired registration requests removed: %d\n", total)
			return nil
		}
	}
	// Return a failure so a scheduler can retry remaining batches.
	return fmt.Errorf("cleanup reached the %d-row limit; rerun to continue", total)
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
