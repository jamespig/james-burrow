package main

import "testing"

func TestValidateArgs(t *testing.T) {
	for _, tc := range []struct {
		args  []string
		valid bool
	}{
		{[]string{"allowlist", "add", "a@example.com"}, true},
		{[]string{"allowlist", "remove", "a@example.com"}, true},
		{[]string{"allowlist", "list"}, true},
		{[]string{"role", "set", "a@example.com", "admin"}, true},
		{[]string{"role", "set", "a@example.com", "member"}, true},
		{[]string{"role", "set", "a@example.com", "owner"}, false},
		{[]string{"allowlist", "add"}, false},
		{[]string{"help"}, false},
		{[]string{"bootstrap", "a@example.test"}, true},
		{[]string{"recover-password", "a@example.test"}, true},
		{[]string{"bootstrap", "a@example.test", "secret"}, false},
	} {
		if (validateArgs(tc.args) == nil) != tc.valid {
			t.Errorf("validateArgs(%v), want valid=%v", tc.args, tc.valid)
		}
	}
}
