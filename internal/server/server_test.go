package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestHealth(t *testing.T) {
	res := httptest.NewRecorder()
	NewHandler(func(context.Context) error { return nil }).ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/health", nil))
	var body map[string]string
	if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &body) != nil || body["status"] != "ok" {
		t.Fatalf("unexpected response: %d %s", res.Code, res.Body.String())
	}
}

func TestReadyDatabaseDown(t *testing.T) {
	r := httptest.NewRecorder()
	NewHandler(func(context.Context) error { return errors.New("db down") }).ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/ready", nil))
	if r.Code != http.StatusServiceUnavailable {
		t.Fatalf("got %d", r.Code)
	}
}
