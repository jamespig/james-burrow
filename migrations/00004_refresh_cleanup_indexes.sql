-- +goose Up
CREATE INDEX sessions_expires_at_idx ON sessions (expires_at, id);
CREATE INDEX refresh_tokens_session_id_idx ON refresh_tokens (session_id);
