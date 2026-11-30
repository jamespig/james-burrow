package main

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/jamespig/james-burrow/internal/auth"
	"github.com/jamespig/james-burrow/internal/config"
	"github.com/jamespig/james-burrow/internal/database"
	"github.com/jamespig/james-burrow/internal/maildev"
	"github.com/jamespig/james-burrow/internal/registration"
	"github.com/jamespig/james-burrow/internal/server"
)

func main() {
	if err := run(); err != nil {
		slog.Error("server stopped", "error", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	keys, err := auth.NewKeys(os.Getenv("JWT_KEY_ID"), os.Getenv("JWT_KEY"), os.Getenv("JWT_OLD_KEY_ID"), os.Getenv("JWT_OLD_KEY"))
	if err != nil {
		return err
	}
	pool, err := database.Open(context.Background(), cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	mux := http.NewServeMux()
	mux.Handle("/", server.NewHandler(pool.Ping, registration.Handler{Service: registration.New(pool, maildev.Mailer{Addr: "127.0.0.1:1025", VerifyURL: "http://" + net.JoinHostPort("localhost", cfg.Port) + "/verify-email"})}))
	authHandler := auth.Handler{Service: &auth.Service{Pool: pool, Keys: keys}}
	mux.HandleFunc("POST /auth/login", authHandler.Login)
	srv := &http.Server{Addr: cfg.Address(), Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	result := make(chan error, 1)
	go func() { slog.Info("starting HTTP server", "address", srv.Addr); result <- srv.ListenAndServe() }()
	select {
	case err := <-result:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return srv.Shutdown(shutdownCtx)
	}
}
