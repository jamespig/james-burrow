// Package identity contains shared identity normalization rules.
package identity

import (
	"errors"
	"net/mail"
	"strings"
)

var ErrInvalidEmail = errors.New("invalid email address")

// NormalizeEmail applies the same policy to allowlist and account identifiers.
func NormalizeEmail(input string) (string, error) {
	email := strings.ToLower(strings.TrimSpace(input))
	address, err := mail.ParseAddress(email)
	if err != nil || address.Address != email || address.Name != "" || strings.ContainsAny(email, "\r\n\t ") || len(email) > 254 {
		return "", ErrInvalidEmail
	}
	return email, nil
}
