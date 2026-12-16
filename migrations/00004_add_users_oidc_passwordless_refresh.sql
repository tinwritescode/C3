-- +goose Up
CREATE TABLE IF NOT EXISTS users (
    id                UUID         PRIMARY KEY,
    email             TEXT         NOT NULL UNIQUE,
    display_name      TEXT         NOT NULL DEFAULT '',
    role              TEXT         NOT NULL DEFAULT 'member',
    email_verified_at TIMESTAMPTZ,
    created_at        TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at        TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS user_identities (
    id               UUID         PRIMARY KEY,
    user_id          UUID         NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    provider         TEXT         NOT NULL,
    issuer           TEXT         NOT NULL,
    provider_subject TEXT         NOT NULL,
    email            TEXT         NOT NULL,
    created_at       TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    UNIQUE (issuer, provider_subject)
);

CREATE INDEX IF NOT EXISTS idx_user_identities_user_id
    ON user_identities (user_id);

CREATE TABLE IF NOT EXISTS auth_challenges (
    id               UUID         PRIMARY KEY,
    email            TEXT         NOT NULL,
    otp_hash         TEXT         NOT NULL,
    magic_token_hash TEXT         NOT NULL UNIQUE,
    attempts         INTEGER      NOT NULL DEFAULT 0,
    max_attempts     INTEGER      NOT NULL DEFAULT 5,
    expires_at       TIMESTAMPTZ  NOT NULL,
    consumed_at      TIMESTAMPTZ,
    created_at       TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_auth_challenges_active_email
    ON auth_challenges (email)
    WHERE consumed_at IS NULL;

CREATE INDEX IF NOT EXISTS idx_auth_challenges_email_created
    ON auth_challenges (email, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_auth_challenges_expires_at
    ON auth_challenges (expires_at);

CREATE TABLE IF NOT EXISTS oidc_auth_states (
    state_hash           TEXT         PRIMARY KEY,
    provider             TEXT         NOT NULL,
    browser_binding_hash TEXT         NOT NULL,
    nonce                TEXT         NOT NULL,
    pkce_verifier        TEXT         NOT NULL,
    redirect_to          TEXT         NOT NULL DEFAULT '',
    expires_at           TIMESTAMPTZ  NOT NULL,
    created_at           TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_oidc_auth_states_expires_at
    ON oidc_auth_states (expires_at);

CREATE TABLE IF NOT EXISTS oidc_exchange_codes (
    code_hash            TEXT        PRIMARY KEY,
    user_id              UUID        NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    browser_binding_hash TEXT        NOT NULL,
    expires_at           TIMESTAMPTZ NOT NULL,
    created_at           TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_oidc_exchange_codes_expires_at
    ON oidc_exchange_codes (expires_at);

CREATE TABLE IF NOT EXISTS refresh_tokens (
    id             UUID         PRIMARY KEY,
    family_id      UUID         NOT NULL,
    user_id        UUID         NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    token_hash     TEXT         NOT NULL UNIQUE,
    expires_at     TIMESTAMPTZ  NOT NULL,
    revoked_at     TIMESTAMPTZ,
    replaced_by_id UUID         REFERENCES refresh_tokens (id) ON DELETE SET NULL,
    created_at     TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_refresh_tokens_family_id
    ON refresh_tokens (family_id);

CREATE INDEX IF NOT EXISTS idx_refresh_tokens_user_id
    ON refresh_tokens (user_id);

CREATE INDEX IF NOT EXISTS idx_refresh_tokens_expires_at
    ON refresh_tokens (expires_at);

-- +goose Down
DROP TABLE IF EXISTS refresh_tokens;
DROP TABLE IF EXISTS oidc_exchange_codes;
DROP TABLE IF EXISTS oidc_auth_states;
DROP TABLE IF EXISTS auth_challenges;
DROP TABLE IF EXISTS user_identities;
DROP TABLE IF EXISTS users;
