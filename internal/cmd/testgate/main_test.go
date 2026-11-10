package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestConsumeRequiresEachNamedTestToPass(t *testing.T) {
	required := []testKey{{"example/package", "TestImportant"}}
	for _, tc := range []struct {
		name, input string
		wantErr     bool
	}{
		{"pass", `{"Action":"pass","Package":"example/package","Test":"TestImportant"}`, false},
		{"skip", `{"Action":"skip","Package":"example/package","Test":"TestImportant"}`, true},
		{"missing", `{"Action":"pass","Package":"other","Test":"TestImportant"}`, true},
		{"failure", `{"Action":"fail","Package":"example/package","Test":"TestImportant"}`, true},
		{"malformed", `not-json`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			err := consume(strings.NewReader(tc.input), &out, required)
			if (err != nil) != tc.wantErr {
				t.Fatalf("got %v; want error %v", err, tc.wantErr)
			}
		})
	}
}

func TestRequiredTestsForRegistrationFeature(t *testing.T) {
	root := t.TempDir()
	base, err := requiredTests(root)
	if err != nil || len(base) != len(baseTests) {
		t.Fatalf("base: %d %v", len(base), err)
	}
	if err := os.MkdirAll(filepath.Join(root, "internal", "registration"), 0755); err != nil {
		t.Fatal(err)
	}
	withFeature, err := requiredTests(root)
	if err != nil || len(withFeature) != len(baseTests)+len(registrationTests) {
		t.Fatalf("feature: %d %v", len(withFeature), err)
	}
}
