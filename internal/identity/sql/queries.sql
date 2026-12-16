-- name: UpsertUserByEmail :one
INSERT INTO users (id, email, display_name, role, email_verified_at, created_at, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $7)
ON CONFLICT (email) DO UPDATE
SET display_name = CASE
        WHEN EXCLUDED.display_name <> '' THEN EXCLUDED.display_name
        ELSE users.display_name
    END,
    email_verified_at = COALESCE(users.email_verified_at, EXCLUDED.email_verified_at),
    updated_at = EXCLUDED.updated_at
RETURNING id, email, display_name, role, email_verified_at, created_at, updated_at;

-- name: GetUserByID :one
SELECT id, email, display_name, role, email_verified_at, created_at, updated_at
FROM users
WHERE id = $1;

-- name: GetUserByEmail :one
SELECT id, email, display_name, role, email_verified_at, created_at, updated_at
FROM users
WHERE email = $1;

-- name: GetUserIdentityByProviderSubject :one
SELECT id, user_id, provider, provider_subject, email, created_at
FROM user_identities
WHERE provider = $1 AND provider_subject = $2;

-- name: LinkUserIdentity :one
INSERT INTO user_identities (id, user_id, provider, provider_subject, email, created_at)
VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT (provider, provider_subject) DO UPDATE
SET email = EXCLUDED.email
RETURNING id, user_id, provider, provider_subject, email, created_at;

-- name: ListUserIdentitiesByUserID :many
SELECT id, user_id, provider, provider_subject, email, created_at
FROM user_identities
WHERE user_id = $1
ORDER BY created_at ASC, id ASC;

-- name: InvalidateActiveChallengesByEmail :exec
UPDATE auth_challenges
SET consumed_at = $2
WHERE email = $1
  AND consumed_at IS NULL;

-- name: CreateAuthChallenge :exec
INSERT INTO auth_challenges (id, email, otp_hash, magic_token_hash, attempts, max_attempts, expires_at, consumed_at, created_at)
VALUES ($1, $2, $3, $4, 0, $5, $6, NULL, $7);

-- name: GetLatestActiveChallengeByEmail :one
SELECT id, email, otp_hash, magic_token_hash, attempts, max_attempts, expires_at, consumed_at, created_at
FROM auth_challenges
WHERE email = $1
  AND consumed_at IS NULL
ORDER BY created_at DESC
LIMIT 1;

-- name: IncrementChallengeAttempts :one
UPDATE auth_challenges
SET attempts = attempts + 1
WHERE id = $1 AND consumed_at IS NULL
RETURNING attempts, max_attempts;

-- name: ConsumeAuthChallenge :execrows
UPDATE auth_challenges
SET consumed_at = $2
WHERE id = $1
  AND consumed_at IS NULL
  AND expires_at > $2
  AND attempts < max_attempts;

-- name: ConsumeAuthChallengeByMagicHash :one
UPDATE auth_challenges
SET consumed_at = $2
WHERE magic_token_hash = $1
  AND consumed_at IS NULL
  AND expires_at > $2
RETURNING id, email, otp_hash, magic_token_hash, attempts, max_attempts, expires_at, consumed_at, created_at;

-- name: InsertOIDCState :exec
INSERT INTO oidc_auth_states (state_hash, provider, nonce, pkce_verifier, redirect_to, expires_at, created_at)
VALUES ($1, $2, $3, $4, $5, $6, $7);

-- name: ConsumeOIDCState :one
DELETE FROM oidc_auth_states
WHERE state_hash = $1
  AND provider = $2
  AND expires_at > $3
RETURNING state_hash, provider, nonce, pkce_verifier, redirect_to, expires_at, created_at;

-- name: InsertRefreshToken :exec
INSERT INTO refresh_tokens (id, family_id, user_id, token_hash, expires_at, revoked_at, replaced_by_id, created_at)
VALUES ($1, $2, $3, $4, $5, NULL, NULL, $6);

-- name: GetRefreshTokenByHashForUpdate :one
SELECT id, family_id, user_id, token_hash, expires_at, revoked_at, replaced_by_id, created_at
FROM refresh_tokens
WHERE token_hash = $1
FOR UPDATE;

-- name: MarkRefreshTokenRotated :exec
UPDATE refresh_tokens
SET revoked_at = $2,
    replaced_by_id = $3
WHERE id = $1;

-- name: RevokeRefreshTokenFamily :exec
UPDATE refresh_tokens
SET revoked_at = COALESCE(revoked_at, $2)
WHERE family_id = $1;
