-- +goose Up
-- Phase 1 of C3's two-release Expand–Contract (Deprecate-before-Drop) policy:
-- Self-hosted OIDC/Passwordless/Refresh code was replaced by Clerk (clerk-sdk-go/v2)
-- behind the narrow auth.Verifier seam. Keep these tables intact during Release N so
-- rolling deployments and rollbacks never fail with "relation does not exist"; drop
-- them in Release N+1 with a `-- safe-drop: deprecated-in=00005 ...` migration.
COMMENT ON TABLE users IS
    'DEPRECATED(00005): self-hosted identity replaced by Clerk — safe to drop in next release';
COMMENT ON TABLE user_identities IS
    'DEPRECATED(00005): self-hosted identity replaced by Clerk — safe to drop in next release';
COMMENT ON TABLE auth_challenges IS
    'DEPRECATED(00005): self-hosted identity replaced by Clerk — safe to drop in next release';
COMMENT ON TABLE oidc_auth_states IS
    'DEPRECATED(00005): self-hosted identity replaced by Clerk — safe to drop in next release';
COMMENT ON TABLE oidc_exchange_codes IS
    'DEPRECATED(00005): self-hosted identity replaced by Clerk — safe to drop in next release';
COMMENT ON TABLE refresh_tokens IS
    'DEPRECATED(00005): self-hosted identity replaced by Clerk — safe to drop in next release';

-- +goose Down
COMMENT ON TABLE refresh_tokens IS NULL;
COMMENT ON TABLE oidc_exchange_codes IS NULL;
COMMENT ON TABLE oidc_auth_states IS NULL;
COMMENT ON TABLE auth_challenges IS NULL;
COMMENT ON TABLE user_identities IS NULL;
COMMENT ON TABLE users IS NULL;
