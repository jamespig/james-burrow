package auth

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const refreshCookieName = "__Host-refresh"
const adminOrigin = "https://admin.jamespig.com"

// ValidateOrigin accepts one HTTPS origin, or loopback HTTP for local development.
func ValidateOrigin(origin string) error {
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || strings.Contains(u.Host, "*") {
		return errors.New("invalid admin origin")
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1" || u.Hostname() == "::1")) {
		return errors.New("admin origin must use HTTPS except loopback")
	}
	return nil
}
func (h Handler) browserOrigin(r *http.Request) bool {
	origin := h.Origin
	if origin == "" {
		origin = adminOrigin
	}
	return ValidateOrigin(origin) == nil && r.Header.Get("Origin") == origin
}
func csrfWithKey(raw string, signingKey []byte) string {
	derive := hmac.New(sha256.New, signingKey)
	derive.Write([]byte("james-burrow/csrf/v1"))
	key := derive.Sum(nil)
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(raw))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}
func (h Handler) csrfValue(raw string) string { return csrfWithKey(raw, h.Service.Keys.Current) }
func (h Handler) cookieCSRF(r *http.Request) (string, bool) {
	c, err := r.Cookie(refreshCookieName)
	if err != nil {
		return "", false
	}
	if _, err = refreshHash(c.Value); err != nil {
		return "", false
	}
	provided := r.Header.Get("X-CSRF-Token")
	expected := h.csrfValue(c.Value)
	valid := len(provided) == len(expected) && subtle.ConstantTimeCompare([]byte(provided), []byte(expected)) == 1
	if !valid && len(h.Service.Keys.Previous) > 0 {
		old := csrfWithKey(c.Value, h.Service.Keys.Previous)
		valid = len(provided) == len(old) && subtle.ConstantTimeCompare([]byte(provided), []byte(old)) == 1
	}
	return c.Value, valid
}
func (h Handler) writeCookie(w http.ResponseWriter, raw string, expires time.Time) {
	seconds := int(time.Until(expires).Seconds())
	if seconds < 1 {
		seconds = -1
	}
	http.SetCookie(w, &http.Cookie{Name: refreshCookieName, Value: raw, Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: seconds})
}
func clearCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{Name: refreshCookieName, Value: "", Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: -1})
}
func jsonOnly(r *http.Request) bool {
	v, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	return err == nil && v == "application/json"
}
func (h Handler) browserResponse(w http.ResponseWriter, result Result) {
	h.writeCookie(w, result.RefreshToken, result.SessionExpiresAt)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(struct {
		AccessToken      string    `json:"access_token"`
		TokenType        string    `json:"token_type"`
		ExpiresIn        int       `json:"expires_in"`
		SessionExpiresAt time.Time `json:"session_expires_at"`
		CSRF             string    `json:"csrf_token"`
	}{result.AccessToken, result.TokenType, result.ExpiresIn, result.SessionExpiresAt, h.csrfValue(result.RefreshToken)})
}

// CSRF returns a per-refresh-token value to same-origin JavaScript after a reload.
func (h Handler) CSRF(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	c, err := r.Cookie(refreshCookieName)
	if err != nil {
		respond(w, 401, "UNAUTHORIZED", "Authentication required.")
		return
	}
	if _, err = refreshHash(c.Value); err != nil {
		respond(w, 401, "UNAUTHORIZED", "Authentication required.")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{"csrf_token": h.csrfValue(c.Value)})
}
func (h Handler) Refresh(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !h.browserOrigin(r) {
		respond(w, 403, "FORBIDDEN", "Access denied.")
		return
	}
	raw, ok := h.cookieCSRF(r)
	if !ok {
		respond(w, 403, "FORBIDDEN", "Access denied.")
		return
	}
	result, err := h.Service.Refresh(r.Context(), raw)
	if errors.Is(err, ErrUnauthorized) {
		clearCookie(w)
		respond(w, 401, "UNAUTHORIZED", "Authentication required.")
		return
	}
	if err != nil {
		respond(w, 503, "SERVICE_UNAVAILABLE", "Please try again later.")
		return
	}
	h.browserResponse(w, result)
}
func (h Handler) Logout(w http.ResponseWriter, r *http.Request) { h.logout(w, r, false) }

func (h Handler) LogoutAll(w http.ResponseWriter, r *http.Request) { h.logout(w, r, true) }

func (h Handler) logout(w http.ResponseWriter, r *http.Request, all bool) {
	w.Header().Set("Cache-Control", "no-store")
	if !h.browserOrigin(r) {
		respond(w, 403, "FORBIDDEN", "Access denied.")
		return
	}
	raw, ok := h.cookieCSRF(r)
	if !ok {
		respond(w, 403, "FORBIDDEN", "Access denied.")
		return
	}
	err := h.Service.Logout(r.Context(), raw, all)
	if errors.Is(err, ErrUnauthorized) {
		clearCookie(w)
		respond(w, 401, "UNAUTHORIZED", "Authentication required.")
		return
	}
	if err != nil {
		respond(w, 503, "SERVICE_UNAVAILABLE", "Please try again later.")
		return
	}
	clearCookie(w)
	w.WriteHeader(http.StatusNoContent)
}
