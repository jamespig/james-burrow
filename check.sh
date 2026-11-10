#!/bin/sh
set -eu

cd "$(dirname "$0")"

if [ -z "${TEST_DATABASE_URL:-}" ]; then
    printf '%s\n' 'ERROR: TEST_DATABASE_URL is required for PostgreSQL integration tests. Use a dedicated test database; see README.md.' >&2
    exit 1
fi

printf '%s\n' 'Checking Go formatting...'
unformatted=$(gofmt -l .)
if [ -n "$unformatted" ]; then
    printf '%s\n' 'ERROR: Run gofmt on the following files:' "$unformatted" >&2
    exit 1
fi

printf '%s\n' 'Running go vet...'
go vet ./...

printf '%s\n' 'Building packages...'
go build ./...

printf '%s\n' 'Running unit and PostgreSQL integration tests...'
go run ./internal/cmd/testgate

printf '%s\n' 'GATE: PASS'
