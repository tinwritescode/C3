-- +goose Up
ALTER TABLE notes
    ADD COLUMN IF NOT EXISTS owner_id TEXT NOT NULL DEFAULT 'demo';

CREATE INDEX IF NOT EXISTS idx_notes_owner_created_at
    ON notes (owner_id, created_at, id);

ALTER TABLE idempotency_keys
    ADD COLUMN IF NOT EXISTS response_headers JSONB NOT NULL DEFAULT '{}'::jsonb;

-- +goose Down
ALTER TABLE idempotency_keys
    DROP COLUMN IF EXISTS response_headers;
DROP INDEX IF EXISTS idx_notes_owner_created_at;
ALTER TABLE notes
    DROP COLUMN IF EXISTS owner_id;
