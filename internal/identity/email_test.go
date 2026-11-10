package identity

import "testing"

func TestNormalizeEmail(t *testing.T) {
	for _, tc := range []struct {
		input, want string
		ok          bool
	}{
		{"  User+Tag@Example.COM  ", "user+tag@example.com", true},
		{"first.last@example.com", "first.last@example.com", true},
		{"", "", false}, {"User <user@example.com>", "", false}, {"one@example.com,two@example.com", "", false}, {"not-an-email", "", false}, {"a @example.com", "", false},
	} {
		got, err := NormalizeEmail(tc.input)
		if (err == nil) != tc.ok || got != tc.want {
			t.Errorf("NormalizeEmail(%q) = %q, %v; want %q, valid %v", tc.input, got, err, tc.want, tc.ok)
		}
	}
}
