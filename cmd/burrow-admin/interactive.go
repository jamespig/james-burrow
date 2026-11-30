package main

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/jamespig/james-burrow/internal/database"
	"github.com/jamespig/james-burrow/internal/identity"
	"github.com/jamespig/james-burrow/internal/management"
	"golang.org/x/term"
)

func interactiveAdmin(url string, args []string, out io.Writer) error {
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		return errors.New("interactive terminal required; input redirection is not supported")
	}

	// A signal must restore terminal echo even if ReadPassword is interrupted.
	terminalState, err := term.GetState(fd)
	if err != nil {
		return errors.New("cannot inspect terminal")
	}
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	done := make(chan struct{})
	defer func() { signal.Stop(signals); close(done); _ = term.Restore(fd, terminalState) }()
	go func() {
		select {
		case <-signals:
			_ = term.Restore(fd, terminalState)
			fmt.Fprintln(out, "\nOperation interrupted.")
			os.Exit(1)
		case <-done:
		}
	}()
	email, err := identity.NormalizeEmail(args[1])
	if err != nil {
		return errors.New("invalid email")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	pool, err := database.Open(ctx, url)
	if err != nil {
		return errors.New("cannot connect to target database")
	}
	defer pool.Close()
	var db, server, port, user string
	err = pool.QueryRow(ctx, `SELECT current_database(),coalesce(inet_server_addr()::text,'local socket'),coalesce(inet_server_port()::text,'unknown'),current_user`).Scan(&db, &server, &port, &user)
	if err != nil {
		return errors.New("cannot identify target database")
	}
	fmt.Fprintf(out, "Target database: %s; server: %s; port: %s; database user: %s\nAction: %s; account: %s\n", db, server, port, user, args[0], email)
	fmt.Fprint(out, "Type YES to confirm target: ")
	// ReadPassword prevents terminal echo and avoids buffering password input.
	confirm, err := term.ReadPassword(fd)
	fmt.Fprintln(out)
	if err != nil {
		return errors.New("cannot read confirmation")
	}
	if string(confirm) != "YES" {
		return errors.New("operation cancelled")
	}
	fmt.Fprint(out, "New password: ")
	first, err := term.ReadPassword(fd)
	fmt.Fprintln(out)
	if err != nil {
		return errors.New("cannot read password")
	}
	defer clear(first)
	fmt.Fprint(out, "Confirm password: ")
	second, err := term.ReadPassword(fd)
	fmt.Fprintln(out)
	if err != nil {
		return errors.New("cannot read password confirmation")
	}
	defer clear(second)
	if subtle.ConstantTimeCompare(first, second) != 1 {
		return errors.New("passwords do not match")
	}
	// Do not reuse the connection deadline while an operator is typing.
	opctx, opcancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer opcancel()
	store := management.New(pool)
	switch args[0] {
	case "bootstrap":
		err = store.BootstrapAdmin(opctx, email, string(first))
	case "recover-password":
		err = store.RecoverAdmin(opctx, email, string(first))
	default:
		return errors.New("invalid operation")
	}
	if err != nil {
		if errors.Is(err, management.ErrAdminExists) || errors.Is(err, management.ErrEmailExists) || errors.Is(err, management.ErrRecoveryTarget) || errors.Is(err, management.ErrSamePassword) || strings.Contains(err.Error(), "password must be") {
			return err
		}
		return errors.New("operation failed; check server-side diagnostics")
	}
	fmt.Fprintln(out, "Operation completed. Sign in with the new credentials.")
	return nil
}
