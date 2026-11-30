// Package auth provides password authentication and access-token verification.
package auth

import (
	"encoding/base64"
	"errors"
	"fmt"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const issuer = "james-burrow"
const audience = "james-burrow-api"

type Keys struct {
	CurrentID  string
	Current    []byte
	PreviousID string
	Previous   []byte
}

func NewKeys(id, key, oldID, oldKey string) (Keys, error) {
	decode := func(s string) ([]byte, error) {
		b, e := base64.RawURLEncoding.DecodeString(s)
		if e != nil || len(b) < 32 {
			return nil, errors.New("key must be unpadded base64url encoding of at least 32 random bytes")
		}
		return b, nil
	}
	if id == "" {
		return Keys{}, errors.New("current key ID required")
	}
	b, e := decode(key)
	if e != nil {
		return Keys{}, e
	}
	k := Keys{CurrentID: id, Current: b}
	if oldID != "" || oldKey != "" {
		if oldID == "" || oldID == id {
			return Keys{}, errors.New("previous key ID missing or duplicated")
		}
		k.Previous, e = decode(oldKey)
		if e != nil {
			return Keys{}, e
		}
		k.PreviousID = oldID
	}
	return k, nil
}

type claims struct {
	SessionID string `json:"sid"`
	Kind      string `json:"kind"`
	jwt.RegisteredClaims
}

func (k Keys) Sign(user, session string, now time.Time) (string, error) {
	c := claims{SessionID: session, Kind: "access", RegisteredClaims: jwt.RegisteredClaims{Issuer: issuer, Subject: user, Audience: jwt.ClaimStrings{audience}, IssuedAt: jwt.NewNumericDate(now), ExpiresAt: jwt.NewNumericDate(now.Add(15 * time.Minute))}}
	t := jwt.NewWithClaims(jwt.SigningMethodHS256, c)
	t.Header["kid"] = k.CurrentID
	t.Header["typ"] = "at+jwt"
	return t.SignedString(k.Current)
}
func (k Keys) Verify(raw string) (string, string, error) {
	c := new(claims)
	t, e := jwt.ParseWithClaims(raw, c, func(t *jwt.Token) (any, error) {
		if t.Header["typ"] != "at+jwt" {
			return nil, errors.New("invalid type")
		}
		id, ok := t.Header["kid"].(string)
		if !ok {
			return nil, errors.New("missing key ID")
		}
		if id == k.CurrentID {
			return k.Current, nil
		}
		if id == k.PreviousID && id != "" {
			return k.Previous, nil
		}
		return nil, errors.New("unknown key")
	}, jwt.WithValidMethods([]string{"HS256"}), jwt.WithIssuer(issuer), jwt.WithAudience(audience), jwt.WithExpirationRequired(), jwt.WithIssuedAt())
	if e != nil || !t.Valid || c.Subject == "" || c.SessionID == "" || c.Kind != "access" || c.IssuedAt == nil || c.ExpiresAt == nil || !c.ExpiresAt.Time.After(c.IssuedAt.Time) || c.ExpiresAt.Time.Sub(c.IssuedAt.Time) > 15*time.Minute {
		return "", "", fmt.Errorf("invalid access token")
	}
	return c.Subject, c.SessionID, nil
}
