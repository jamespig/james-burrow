package server

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/jamespig/james-burrow/internal/registration"
)

type PingFunc func(context.Context) error

func NewHandler(ping PingFunc, handlers ...registration.Handler) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /verify-email", verificationPage)
	if len(handlers) > 0 {
		h := handlers[0]
		mux.HandleFunc("POST /auth/register", h.Register)
		mux.HandleFunc("POST /auth/email/resend", h.Resend)
		mux.HandleFunc("POST /auth/email/verify", h.Verify)
	}
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) { writeStatus(w, http.StatusOK, "ok") })
	mux.HandleFunc("GET /ready", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if err := ping(ctx); err != nil {
			writeStatus(w, http.StatusServiceUnavailable, "unavailable")
			return
		}
		writeStatus(w, http.StatusOK, "ok")
	})
	return mux
}
func writeStatus(w http.ResponseWriter, code int, status string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"status": status})
}
