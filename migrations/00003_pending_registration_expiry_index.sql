-- +goose Up
CREATE INDEX pending_registrations_expiry_idx ON pending_registrations (expires_at, email);

-- +goose Down
DROP INDEX pending_registrations_expiry_idx;
