// cleanup-refresh removes expired session refresh-token hashes in bounded batches.
package main

import (
	"context"
	"fmt"
	"github.com/jamespig/james-burrow/internal/auth"
	"github.com/jamespig/james-burrow/internal/config"
	"github.com/jamespig/james-burrow/internal/database"
	"os"
	"time"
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
	const size = 500
	var total int64
	for i := 0; i < 100; i++ {
		n, err := auth.CleanupExpiredRefreshBatch(ctx, pool, size)
		if err != nil {
			return fmt.Errorf("cleanup failed after %d deletions", total)
		}
		total += n
		if n < size {
			fmt.Printf("Expired refresh token records removed: %d\n", total)
			return nil
		}
	}
	return fmt.Errorf("cleanup reached the %d-row limit; rerun to continue", total)
}
func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
