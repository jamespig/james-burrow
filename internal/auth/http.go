package auth

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
)

type Handler struct {
	Service *Service
	Origin  string
}

func respond(w http.ResponseWriter, status int, code, message string) {
	var id [12]byte
	_, _ = rand.Read(id[:])
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"code": code, "message": message, "request_id": hex.EncodeToString(id[:])}})
}
func (h Handler) Login(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !h.browserOrigin(r) {
		respond(w, 403, "FORBIDDEN", "Access denied.")
		return
	}
	if !jsonOnly(r) {
		respond(w, 400, "INVALID_INPUT", "Invalid input.")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8192)
	var in struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if d.Decode(&in) != nil || d.Decode(&struct{}{}) != io.EOF {
		respond(w, 400, "INVALID_INPUT", "Invalid input.")
		return
	}
	result, e := h.Service.Login(r.Context(), in.Email, in.Password)
	if errors.Is(e, ErrCredentials) {
		respond(w, 401, "INVALID_CREDENTIALS", "Invalid credentials.")
		return
	}
	if e != nil {
		respond(w, 503, "SERVICE_UNAVAILABLE", "Please try again later.")
		return
	}
	h.browserResponse(w, result)
}
func (h Handler) Protect(next http.Handler, admin bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		parts := strings.Fields(r.Header.Get("Authorization"))
		if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
			respond(w, 401, "UNAUTHORIZED", "Authentication required.")
			return
		}
		principal, e := h.Service.AuthenticateIdentity(r.Context(), parts[1])
		if errors.Is(e, ErrUnauthorized) {
			respond(w, 401, "UNAUTHORIZED", "Authentication required.")
			return
		}
		if e != nil {
			respond(w, 503, "SERVICE_UNAVAILABLE", "Please try again later.")
			return
		}
		if admin && principal.Role != "admin" {
			respond(w, 403, "FORBIDDEN", "Access denied.")
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), principalKey{}, principal)))
	})
}

type principalKey struct{}

func PrincipalFromContext(ctx context.Context) (Principal, bool) {
	p, ok := ctx.Value(principalKey{}).(Principal)
	return p, ok
}
