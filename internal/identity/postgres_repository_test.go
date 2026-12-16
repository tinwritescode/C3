package identity_test

import (
	"context"
	"net/url"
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
		trustEmailLink: true,
		claims: identity.OIDCClaims{
			Issuer:        identity.GoogleIssuerURL,
			Subject:       "pg-sub-" + uuid.NewString(),
			Email:         "pg-" + uuid.NewString() + "@gmail.com",
			EmailVerified: true,
			DisplayName:   "Postgres User",
		},
	}

	repo := identity.NewPostgresRepository(pool)
	svc, err := identity.NewService(repo, tm, mail, []identity.OIDCProvider{googleStub}, identity.ServiceConfig{
		FrontendBaseURL:            "https://app.example.com",
		OTPSecret:                  "pg-identity-test-secret-32-bytes!",
		PasswordlessTTL:            10 * time.Minute,
		PasswordlessMaxAttempt:     3,
		PasswordlessResendCooldown: 0,
		OIDCStateTTL:               10 * time.Minute,
		RefreshTokenTTL:            24 * time.Hour,
		AllowedRedirectOrigins:     []string{"https://app.example.com"},
	}, zap.NewNop())
	require.NoError(t, err)

	email := googleStub.claims.Email

	// 1. Passwordless OTP against real PostgreSQL (atomic FOR UPDATE lock + consumption).
	require.NoError(t, svc.StartPasswordless(ctx, email))
	otp := otpRegex.FindStringSubmatch(mail.last().TextBody)[1]
	pwPair, err := svc.VerifyPasswordlessOTP(ctx, email, otp)
	require.NoError(t, err)
	assert.Equal(t, email, pwPair.User.Email)

	_, err = svc.VerifyPasswordlessOTP(ctx, email, otp)
	require.ErrorIs(t, err, identity.ErrInvalidOTPCode)

	// 2. Google OIDC login with browser binding + 60s exchange code links to SAME Postgres user.
	startRes, err := svc.StartOIDC(ctx, "google", "https://app.example.com/cb")
	require.NoError(t, err)
	cbRes, err := svc.CompleteOIDC(ctx, "google", googleStub.lastState, "pg-code", "", startRes.BrowserBindingCookie)
	require.NoError(t, err)
	parsedRedirect, err := url.Parse(cbRes.RedirectURL)
	require.NoError(t, err)
	oidcPair, err := svc.ExchangeOIDCCode(ctx, parsedRedirect.Query().Get("code"), startRes.BrowserBindingCookie)
	require.NoError(t, err)
	assert.Equal(t, pwPair.User.ID, oidcPair.User.ID)

	// 2b. Pre-account hijacking defense in real Postgres (both Passwordless AND Trusted Google OIDC):
	//     untrusted OIDC creates unverified user first; verified login deletes it via ON DELETE CASCADE
	//     and assigns a brand-new user_id (cascading identities, refresh tokens, and pending exchange codes).
	untrustedPG := &stubOIDCProvider{
		info: identity.ProviderInfo{
			Name:        "custom",
			DisplayName: "Custom",
			Issuer:      "https://untrusted.pg.example",
		},
		trustEmailLink: false,
		claims: identity.OIDCClaims{
			Issuer:        "https://untrusted.pg.example",
			Subject:       "pg-att-" + uuid.NewString(),
			Email:         "prehijack-" + uuid.NewString() + "@gmail.com",
			EmailVerified: true,
		},
	}
	trustedPG := &stubOIDCProvider{
		info: identity.ProviderInfo{
			Name:        "google",
			DisplayName: "Google",
			Issuer:      identity.GoogleIssuerURL,
		},
		trustEmailLink: true,
		claims: identity.OIDCClaims{
			Issuer:        identity.GoogleIssuerURL,
			Subject:       "pg-google-" + uuid.NewString(),
			Email:         untrustedPG.claims.Email,
			EmailVerified: true,
			DisplayName:   "Real Owner",
		},
	}
	svcMulti, err := identity.NewService(repo, tm, mail, []identity.OIDCProvider{untrustedPG, trustedPG}, identity.ServiceConfig{
		FrontendBaseURL: "https://app.example.com",
		OTPSecret:       "pg-identity-test-secret-32-bytes!",
	}, zap.NewNop())
	require.NoError(t, err)

	attStart, err := svcMulti.StartOIDC(ctx, "custom", "")
	require.NoError(t, err)
	attCB, err := svcMulti.CompleteOIDC(ctx, "custom", untrustedPG.lastState, "code-att", "", attStart.BrowserBindingCookie)
	require.NoError(t, err)
	assert.Nil(t, attCB.TokenPair.User.EmailVerifiedAt)

	// Reclaim via Trusted Google OIDC -> brand-new user_id, only Google identity survives, attacker token gone.
	vicStart, err := svcMulti.StartOIDC(ctx, "google", "")
	require.NoError(t, err)
	vicCB, err := svcMulti.CompleteOIDC(ctx, "google", trustedPG.lastState, "code-vic", "", vicStart.BrowserBindingCookie)
	require.NoError(t, err)
	assert.NotNil(t, vicCB.TokenPair.User.EmailVerifiedAt)
	assert.NotEqual(t, attCB.TokenPair.User.ID, vicCB.TokenPair.User.ID)

	vicProf, err := svcMulti.GetProfile(ctx, vicCB.TokenPair.User.ID)
	require.NoError(t, err)
	require.Len(t, vicProf.Identities, 1)
	assert.Equal(t, identity.GoogleIssuerURL, vicProf.Identities[0].Issuer)
	_, err = svcMulti.Refresh(ctx, attCB.TokenPair.RefreshToken)
	require.ErrorIs(t, err, identity.ErrInvalidRefreshToken)

	// Replaying state fails.
	_, err = svc.CompleteOIDC(ctx, "google", googleStub.lastState, "pg-code", "", startRes.BrowserBindingCookie)
	require.ErrorIs(t, err, identity.ErrInvalidOIDCState)

	prof, err := svc.GetProfile(ctx, oidcPair.User.ID)
	require.NoError(t, err)
	require.Len(t, prof.Identities, 1)
	assert.Equal(t, identity.GoogleIssuerURL, prof.Identities[0].Issuer)

	// 3. Family-serialized Refresh Token rotation & RFC 9700 reuse revocation in Postgres.
	rot1, err := svc.Refresh(ctx, oidcPair.RefreshToken)
	require.NoError(t, err)
	assert.NotEqual(t, oidcPair.RefreshToken, rot1.RefreshToken)

	_, err = svc.Refresh(ctx, oidcPair.RefreshToken)
	require.ErrorIs(t, err, identity.ErrRefreshTokenReused)

	_, err = svc.Refresh(ctx, rot1.RefreshToken)
	require.ErrorIs(t, err, identity.ErrInvalidRefreshToken)

	// 4. Clean logout revokes session family without raising a false reuse alert.
	require.NoError(t, svc.Logout(ctx, pwPair.RefreshToken))
	_, err = svc.Refresh(ctx, pwPair.RefreshToken)
	require.ErrorIs(t, err, identity.ErrInvalidRefreshToken)
}
