package identity_test

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/tinwritescode/C3/internal/config"
	"github.com/tinwritescode/C3/internal/identity"
	"github.com/tinwritescode/C3/internal/platform/auth"
	"github.com/tinwritescode/C3/internal/platform/database"
	"github.com/tinwritescode/C3/migrations"
)

func TestPostgresIdentityIntegration(t *testing.T) {
	dbURL := os.Getenv("TEST_DATABASE_URL")
	if dbURL == "" {
		t.Skip("skipping Postgres identity test: set TEST_DATABASE_URL to run")
	}

	ctx := context.Background()
	cfg := config.Config{
		DatabaseURL:       dbURL,
		DBMaxConns:        5,
		DBMinConns:        0,
		DBMaxConnLifetime: 5 * time.Minute,
		DBMaxConnIdleTime: 1 * time.Minute,
		DBConnectTimeout:  5 * time.Second,
	}
	pool, err := database.Connect(ctx, cfg, zap.NewNop())
	require.NoError(t, err)
	defer pool.Close()

	require.NoError(t, database.Migrate(ctx, pool, migrations.FS, zap.NewNop()))

	tm, err := auth.NewTokenManager("pg-identity-test-secret-32-bytes!", "c3-pg-test", 15*time.Minute)
	require.NoError(t, err)
	mail := &spyMailer{}
	googleStub := &stubOIDCProvider{
		info: identity.ProviderInfo{
			Name:        "google",
			DisplayName: "Google",
			Issuer:      identity.GoogleIssuerURL,
		},
		claims: identity.OIDCClaims{
			Subject:       "pg-sub-" + uuid.NewString(),
			Email:         "pg-" + uuid.NewString() + "@example.com",
			EmailVerified: true,
			DisplayName:   "Postgres User",
		},
	}

	repo := identity.NewPostgresRepository(pool)
	svc := identity.NewService(repo, tm, mail, []identity.OIDCProvider{googleStub}, identity.ServiceConfig{
		PublicBaseURL:          "https://c3-api.example.com",
		PasswordlessTTL:        10 * time.Minute,
		PasswordlessMaxAttempt: 3,
		OIDCStateTTL:           10 * time.Minute,
		RefreshTokenTTL:        24 * time.Hour,
	}, zap.NewNop())

	email := googleStub.claims.Email

	// 1. Passwordless OTP against real PostgreSQL.
	require.NoError(t, svc.StartPasswordless(ctx, email))
	otp := otpRegex.FindStringSubmatch(mail.last().TextBody)[1]
	pwPair, err := svc.VerifyPasswordlessOTP(ctx, email, otp)
	require.NoError(t, err)
	assert.Equal(t, email, pwPair.User.Email)

	// Replaying consumed OTP fails in Postgres.
	_, err = svc.VerifyPasswordlessOTP(ctx, email, otp)
	require.ErrorIs(t, err, identity.ErrInvalidOTPCode)

	// 2. Google OIDC login links to the SAME Postgres user & consumes state atomically.
	_, err = svc.StartOIDC(ctx, "google", "")
	require.NoError(t, err)
	oidcPair, _, err := svc.CompleteOIDC(ctx, "google", googleStub.lastState, "pg-code")
	require.NoError(t, err)
	assert.Equal(t, pwPair.User.ID, oidcPair.User.ID)

	_, _, err = svc.CompleteOIDC(ctx, "google", googleStub.lastState, "pg-code")
	require.ErrorIs(t, err, identity.ErrInvalidOIDCState)

	prof, err := svc.GetProfile(ctx, oidcPair.User.ID)
	require.NoError(t, err)
	require.Len(t, prof.Identities, 1)
	assert.Equal(t, "google", prof.Identities[0].Provider)

	// 3. Transactional Refresh Token rotation & RFC 9700 family reuse revocation in Postgres.
	rot1, err := svc.Refresh(ctx, oidcPair.RefreshToken)
	require.NoError(t, err)
	assert.NotEqual(t, oidcPair.RefreshToken, rot1.RefreshToken)

	// Presenting old token revokes the whole family in Postgres (commits revocation!).
	_, err = svc.Refresh(ctx, oidcPair.RefreshToken)
	require.ErrorIs(t, err, identity.ErrRefreshTokenReused)

	// Even the newly rotated token in the same family is now revoked!
	_, err = svc.Refresh(ctx, rot1.RefreshToken)
	require.ErrorIs(t, err, identity.ErrRefreshTokenReused)

	// 4. Logout revokes active session family cleanly.
	require.NoError(t, svc.Logout(ctx, pwPair.RefreshToken))
	_, err = svc.Refresh(ctx, pwPair.RefreshToken)
	require.ErrorIs(t, err, identity.ErrRefreshTokenReused)
}
