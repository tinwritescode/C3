-- +goose Up
ALTER TABLE notes
    ADD COLUMN IF NOT EXISTS version    INTEGER     NOT NULL DEFAULT 1,
    ADD COLUMN IF NOT EXISTS updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW();

CREATE TABLE IF NOT EXISTS idempotency_keys (
    principal_id  TEXT        NOT NULL,
    key           TEXT        NOT NULL,
    method        TEXT        NOT NULL,
    path          TEXT        NOT NULL,
    request_hash  TEXT        NOT NULL,
    status        TEXT        NOT NULL DEFAULT 'in_progress',
    response_code INTEGER     NOT NULL DEFAULT 0,
    response_body BYTEA       NOT NULL DEFAULT ''::bytea,
    content_type  TEXT        NOT NULL DEFAULT 'application/json',
    created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    expires_at    TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (principal_id, key)
);

CREATE INDEX IF NOT EXISTS idx_idempotency_keys_expires_at
    ON idempotency_keys (expires_at);

-- +goose Down
DROP TABLE IF EXISTS idempotency_keys;
ALTER TABLE notes
    DROP COLUMN IF EXISTS updated_at,
    DROP COLUMN IF EXISTS version;
