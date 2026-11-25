package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLocalVerificationPage(t *testing.T) {
	rr := httptest.NewRecorder()
	NewHandler(func(context.Context) error { return nil }).ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/verify-email", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("expected local verification page, got %d", rr.Code)
	}
	if rr.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Fatal("expected no-referrer policy")
	}
	if !strings.Contains(rr.Header().Get("Cache-Control"), "no-store") {
		t.Fatal("verification page must not be cached")
	}
	if !strings.Contains(rr.Body.String(), "/auth/email/verify") {
		t.Fatal("expected page to use verification API")
	}
}
