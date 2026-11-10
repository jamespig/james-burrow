package config

import "testing"

func TestPort(t *testing.T) {
	for _, tc := range []struct {
		value string
		valid bool
	}{{"", true}, {"8081", true}, {"0", false}, {"65536", false}, {"oops", false}} {
		t.Run(tc.value, func(t *testing.T) {
			t.Setenv("DATABASE_URL", "postgres://example")
			t.Setenv("PORT", tc.value)
			_, err := Load()
			if (err == nil) != tc.valid {
				t.Fatalf("port %q: %v", tc.value, err)
			}
		})
	}
}

func TestMissingDatabaseURL(t *testing.T) {
	t.Setenv("PORT", "8080")
	t.Setenv("DATABASE_URL", "")
	if _, err := Load(); err == nil {
		t.Fatal("expected DATABASE_URL error")
	}
}
