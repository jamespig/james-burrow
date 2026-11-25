-- +goose Up
CREATE TABLE pending_registrations (
    email text PRIMARY KEY CHECK (email <> '' AND email = lower(btrim(email))),
    token_hash text NOT NULL UNIQUE CHECK (token_hash <> ''),
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL CHECK (expires_at > created_at)
);

-- +goose Down
DROP TABLE pending_registrations;
