// testgate runs the test suite and requires the critical integration tests to pass.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
)

type event struct {
	Action  string
	Package string
	Test    string
	Output  string
}
type testKey struct {
	Package string
	Test    string
}

var baseTests = []testKey{
	{"github.com/jamespig/james-burrow/internal/articles", "TestIntegrationArticleLifecycle"},
	{"github.com/jamespig/james-burrow/internal/database", "TestIntegrationArticleConstraints"},
	{"github.com/jamespig/james-burrow/cmd/cleanup-refresh", "TestIntegrationCleanupRefreshCommand"},
	{"github.com/jamespig/james-burrow/internal/management", "TestIntegrationAdminRecovery"},
	{"github.com/jamespig/james-burrow/internal/auth", "TestIntegrationLoginSession"},
	{"github.com/jamespig/james-burrow/internal/database", "TestIntegrationMigrationAndConstraints"},
	{"github.com/jamespig/james-burrow/internal/management", "TestIntegrationManagement"},
	{"github.com/jamespig/james-burrow/cmd/burrow-admin", "TestIntegrationAdminCommands"},
}
var registrationTests = []testKey{
	{"github.com/jamespig/james-burrow/internal/registration", "TestIntegrationRegistrationHTTP"},
	{"github.com/jamespig/james-burrow/internal/registration", "TestIntegrationCleanupExpired"},
	{"github.com/jamespig/james-burrow/internal/server", "TestIntegrationRegistrationRouter"},
	{"github.com/jamespig/james-burrow/internal/maildev", "TestLocalSMTP"},
	{"github.com/jamespig/james-burrow/internal/maildev", "TestRejectNonLocalSMTP"},
}

// Registration has not yet been committed. Once either feature package exists,
// all of its critical integration and SMTP tests must pass.
func requiredTests(root string) ([]testKey, error) {
	tests := append([]testKey(nil), baseTests...)
	for _, path := range []string{"internal/registration", "internal/maildev"} {
		_, err := os.Stat(filepath.Join(root, path))
		if err == nil {
			return append(tests, registrationTests...), nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("inspect %s: %w", path, err)
		}
	}
	return tests, nil
}

func consume(in io.Reader, out io.Writer, required []testKey) error {
	decoder := json.NewDecoder(in)
	result := make(map[testKey]string)
	for {
		var e event
		if err := decoder.Decode(&e); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return fmt.Errorf("invalid test output: %w", err)
		}
		if e.Output != "" {
			if _, err := io.WriteString(out, e.Output); err != nil {
				return err
			}
		}
		if e.Test != "" && (e.Action == "pass" || e.Action == "fail" || e.Action == "skip") {
			result[testKey{e.Package, e.Test}] = e.Action
		}
	}
	for _, key := range required {
		if result[key] != "pass" {
			return fmt.Errorf("required test %s/%s did not pass (result: %s)", key.Package, key.Test, result[key])
		}
	}
	return nil
}
func run() error {
	required, err := requiredTests(".")
	if err != nil {
		return err
	}
	cmd := exec.Command("go", "test", "-json", "-count=1", "./...")
	cmd.Stderr = os.Stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err = cmd.Start(); err != nil {
		return err
	}
	consumeErr := consume(stdout, os.Stdout, required)
	// Drain the pipe if parsing fails so the child cannot block while exiting.
	if consumeErr != nil {
		_, _ = io.Copy(io.Discard, stdout)
	}
	waitErr := cmd.Wait()
	if consumeErr != nil {
		return consumeErr
	}
	if waitErr != nil {
		return fmt.Errorf("go test failed: %w", waitErr)
	}
	return nil
}
func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "ERROR:", err)
		os.Exit(1)
	}
}
