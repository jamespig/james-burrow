package registration

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
)

type Handler struct{ Service *Service }
type request struct {
	Email string `json:"email"`
}

func (h Handler) Register(w http.ResponseWriter, r *http.Request) {
	var in request
	if !decode(w, r, &in) {
		return
	}
	err := h.Service.Register(r.Context(), in.Email)
	if errors.Is(err, ErrInvalidInput) {
		respondError(w, http.StatusBadRequest, "INVALID_INPUT", "Invalid input.")
		return
	}
	if errors.Is(err, ErrMailDelivery) {
		slog.Error("verification delivery failed")
		generic(w)
		return
	}
	if err != nil {
		slog.Error("registration failed", "category", "internal")
		respondError(w, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "Please try again later.")
		return
	}
	generic(w)
}
func (h Handler) Resend(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Email string `json:"email"`
	}
	if !decode(w, r, &in) {
		return
	}
	err := h.Service.Resend(r.Context(), in.Email)
	if errors.Is(err, ErrInvalidInput) {
		respondError(w, http.StatusBadRequest, "INVALID_INPUT", "Invalid input.")
		return
	}
	if errors.Is(err, ErrMailDelivery) {
		slog.Error("verification delivery failed")
		generic(w)
		return
	}
	if err != nil {
		slog.Error("verification resend failed", "category", "internal")
		respondError(w, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "Please try again later.")
		return
	}
	generic(w)
}
func (h Handler) Verify(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Token       string `json:"token"`
		Password    string `json:"password"`
		DisplayName string `json:"display_name"`
	}
	if !decode(w, r, &in) {
		return
	}
	err := h.Service.Complete(r.Context(), in.Token, in.Password, in.DisplayName)
	if errors.Is(err, ErrInvalidInput) {
		respondError(w, http.StatusBadRequest, "INVALID_INPUT", "Invalid input.")
		return
	}
	if errors.Is(err, ErrInvalidToken) {
		respondError(w, http.StatusBadRequest, "INVALID_TOKEN", "Verification link is invalid or expired.")
		return
	}
	if err != nil {
		slog.Error("verification failed", "category", "internal")
		respondError(w, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "Please try again later.")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
func decode(w http.ResponseWriter, r *http.Request, target any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 8192)
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if err := d.Decode(target); err != nil {
		respondError(w, http.StatusBadRequest, "INVALID_INPUT", "Invalid input.")
		return false
	}
	if d.Decode(&struct{}{}) != io.EOF {
		respondError(w, http.StatusBadRequest, "INVALID_INPUT", "Invalid input.")
		return false
	}
	return true
}
func generic(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	_ = json.NewEncoder(w).Encode(map[string]string{"message": "If eligible, further instructions will be sent."})
}
func respondError(w http.ResponseWriter, status int, code, message string) {
	var b [12]byte
	_, _ = rand.Read(b[:])
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"code": code, "message": message, "request_id": hex.EncodeToString(b[:])}})
}
