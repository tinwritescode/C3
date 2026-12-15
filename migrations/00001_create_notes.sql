-- +goose Up
CREATE TABLE IF NOT EXISTS notes (
    id         UUID PRIMARY KEY,
    title      VARCHAR(120) NOT NULL,
    body       TEXT         NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_notes_created_at ON notes (created_at, id);

-- +goose Down
-- Note: Down migrations are only for local development rollbacks, never for
-- production rolling deployments. See migrations/DEPRECATED.md for the
-- two-phase Deprecate-before-Drop rule.
DROP TABLE IF EXISTS notes;
