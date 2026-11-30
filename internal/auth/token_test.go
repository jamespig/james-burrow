package auth

import (
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

func TestTokenRotationAndExpiry(t *testing.T) {
	key := base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat("a", 32)))
	next := base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat("b", 32)))
	old, e := NewKeys("old", key, "", "")
	if e != nil {
		t.Fatal(e)
	}
	token, e := old.Sign("user", "session", time.Now())
	if e != nil {
		t.Fatal(e)
	}
	rotated, e := NewKeys("new", next, "old", key)
	if e != nil {
		t.Fatal(e)
	}
	if u, s, e := rotated.Verify(token); e != nil || u != "user" || s != "session" {
		t.Fatal("old token rejected")
	}
	fresh, e := rotated.Sign("user", "session", time.Now())
	if e != nil {
		t.Fatal(e)
	}
	if _, _, e = rotated.Verify(fresh); e != nil {
		t.Fatal("current token rejected")
	}
	if _, _, e = old.Verify(fresh); e == nil {
		t.Fatal("new key accepted by old verifier")
	}
	withoutOld, _ := NewKeys("new", next, "", "")
	if _, _, e = withoutOld.Verify(token); e == nil {
		t.Fatal("removed key accepted")
	}
	expired, _ := old.Sign("user", "session", time.Now().Add(-16*time.Minute))
	if _, _, e = rotated.Verify(expired); e == nil {
		t.Fatal("expired token accepted")
	}
	parts := strings.Split(token, ".")
	parts[2] = strings.Repeat("A", len(parts[2]))
	if _, _, e = rotated.Verify(strings.Join(parts, ".")); e == nil {
		t.Fatal("tampered token accepted")
	}
}
func TestKeysRejectInvalidConfiguration(t *testing.T) {
	if _, e := NewKeys("x", "short", "", ""); e == nil {
		t.Fatal("short key accepted")
	}
	key := base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat("x", 32)))
	if _, e := NewKeys("x", key, "x", key); e == nil {
		t.Fatal("duplicate id accepted")
	}
}

func TestTokenRejectsIncorrectClaimsAndAlgorithm(t *testing.T) {
	key := base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat("x", 32)))
	keys, _ := NewKeys("key", key, "", "")
	now := time.Now()
	base := claims{SessionID: "session", Kind: "access", RegisteredClaims: jwt.RegisteredClaims{Issuer: issuer, Subject: "user", Audience: jwt.ClaimStrings{audience}, IssuedAt: jwt.NewNumericDate(now), ExpiresAt: jwt.NewNumericDate(now.Add(15 * time.Minute))}}
	for _, tc := range []struct {
		name   string
		mutate func(*claims)
		method jwt.SigningMethod
		kid    string
		typ    string
	}{
		{"issuer", func(c *claims) { c.Issuer = "other" }, jwt.SigningMethodHS256, "key", "at+jwt"},
		{"audience", func(c *claims) { c.Audience = jwt.ClaimStrings{"other"} }, jwt.SigningMethodHS256, "key", "at+jwt"},
		{"kind", func(c *claims) { c.Kind = "refresh" }, jwt.SigningMethodHS256, "key", "at+jwt"},
		{"long expiry", func(c *claims) { c.ExpiresAt = jwt.NewNumericDate(now.Add(time.Hour)) }, jwt.SigningMethodHS256, "key", "at+jwt"},
		{"unknown key", func(c *claims) {}, jwt.SigningMethodHS256, "unknown", "at+jwt"},
		{"wrong type", func(c *claims) {}, jwt.SigningMethodHS256, "key", "JWT"},
		{"wrong algorithm", func(c *claims) {}, jwt.SigningMethodHS384, "key", "at+jwt"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := base
			tc.mutate(&c)
			token := jwt.NewWithClaims(tc.method, c)
			token.Header["kid"] = tc.kid
			token.Header["typ"] = tc.typ
			raw, e := token.SignedString(keys.Current)
			if e != nil {
				t.Fatal(e)
			}
			if _, _, e = keys.Verify(raw); e == nil {
				t.Fatal("invalid token accepted")
			}
		})
	}
}
