// burrow-admin is an operator-only command; it is not exposed via HTTP.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jamespig/james-burrow/internal/config"
	"github.com/jamespig/james-burrow/internal/database"
	"github.com/jamespig/james-burrow/internal/management"
)

const usage = `Usage:
  burrow-admin allowlist add <email>
  burrow-admin allowlist remove <email>
  burrow-admin allowlist list
  burrow-admin role set <email> <admin|member>
  burrow-admin bootstrap <email>
  burrow-admin recover-password <email>`

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
func run(args []string, out io.Writer) error {
	if err := validateArgs(args); err != nil {
		return err
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	if len(args) == 2 && (args[0] == "bootstrap" || args[0] == "recover-password") {
		return interactiveAdmin(cfg.DatabaseURL, args, out)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	pool, err := database.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	return execute(ctx, pool, args, out)
}
func validateArgs(args []string) error {
	if len(args) == 2 && (args[0] == "bootstrap" || args[0] == "recover-password") && args[1] != "" {
		return nil
	}
	if len(args) == 2 && args[0] == "allowlist" && args[1] == "list" {
		return nil
	}
	if len(args) == 3 && args[0] == "allowlist" && (args[1] == "add" || args[1] == "remove") {
		return nil
	}
	if len(args) == 4 && args[0] == "role" && args[1] == "set" && (args[3] == "admin" || args[3] == "member") {
		return nil
	}
	return errors.New(usage)
}
func execute(ctx context.Context, pool *pgxpool.Pool, args []string, out io.Writer) error {
	if err := validateArgs(args); err != nil {
		return err
	}
	store := management.New(pool)
	switch {
	case args[0] == "allowlist" && args[1] == "list":
		emails, err := store.ListEmails(ctx)
		if err != nil {
			return err
		}
		for _, email := range emails {
			if _, err := fmt.Fprintln(out, email); err != nil {
				return err
			}
		}
		return nil
	case args[0] == "allowlist" && args[1] == "add":
		changed, err := store.AddEmail(ctx, args[2])
		if err != nil {
			return err
		}
		if changed {
			_, err = fmt.Fprintln(out, "Allowlist entry added.")
		} else {
			_, err = fmt.Fprintln(out, "Allowlist entry already exists.")
		}
		return err
	case args[0] == "allowlist" && args[1] == "remove":
		changed, err := store.RemoveEmail(ctx, args[2])
		if err != nil {
			return err
		}
		if changed {
			_, err = fmt.Fprintln(out, "Allowlist entry removed.")
		} else {
			_, err = fmt.Fprintln(out, "Allowlist entry was not present.")
		}
		return err
	default:
		changed, err := store.SetRole(ctx, args[2], args[3])
		if err != nil {
			return err
		}
		if changed {
			_, err = fmt.Fprintln(out, "Role updated.")
		} else {
			_, err = fmt.Fprintln(out, "Role already set.")
		}
		return err
	}
}
