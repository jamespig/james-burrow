package auth

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestValidateOrigin(t *testing.T) {
	for _, tc := range []struct {
		origin string
		valid  bool
	}{
		{"https://admin.jamespig.com", true}, {"http://localhost:5173", true},
		{"http://admin.jamespig.com", false}, {"https://*.jamespig.com", false},
		{"https://admin.jamespig.com/path", false}, {"https://example.com?x=1", false},
		{"https://user@example.com", false}, {"null", false},
	} {
		t.Run(tc.origin, func(t *testing.T) {
			if (ValidateOrigin(tc.origin) == nil) != tc.valid {
				t.Fatal("origin validation mismatch")
			}
		})
	}
}
func TestCSRFKeyRotation(t *testing.T) {
	a := base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat("a", 32)))
	b := base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat("b", 32)))
	old, _ := NewKeys("old", a, "", "")
	newKeys, _ := NewKeys("new", b, "old", a)
	oldHandler := Handler{Service: &Service{Keys: old}}
	newHandler := Handler{Service: &Service{Keys: newKeys}}
	raw := base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat("r", 32)))
	request := httptest.NewRequest("POST", "/auth/refresh", nil)
	request.AddCookie(&http.Cookie{Name: refreshCookieName, Value: raw})
	request.Header.Set("X-CSRF-Token", oldHandler.csrfValue(raw))
	if _, ok := newHandler.cookieCSRF(request); !ok {
		t.Fatal("old csrf rejected during key rotation")
	}
	other := base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat("s", 32)))
	request = httptest.NewRequest("POST", "/auth/refresh", nil)
	request.AddCookie(&http.Cookie{Name: refreshCookieName, Value: other})
	request.Header.Set("X-CSRF-Token", oldHandler.csrfValue(raw))
	if _, ok := newHandler.cookieCSRF(request); ok {
		t.Fatal("csrf accepted for different refresh token")
	}
}
