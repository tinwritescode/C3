package identity_test

import (
	"context"
	"net/url"
	"regexp"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/tinwritescode/C3/internal/identity"
	"github.com/tinwritescode/C3/internal/platform/auth"
	"github.com/tinwritescode/C3/internal/platform/mailer"
)

type spyMailer struct {
	mu       sync.Mutex
	messages []mailer.Message
}

func (m *spyMailer) Send(_ context.Context, msg mailer.Message) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.messages = append(m.messages, msg)
	return nil
}

func (m *spyMailer) last() mailer.Message {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.messages[len(m.messages)-1]
}

type stubOIDCProvider struct {
	info      identity.ProviderInfo
	claims    identity.OIDCClaims
	err       error
	lastState string
	lastNonce string
	lastPKCE  string
}

func (p *stubOIDCProvider) Info() identity.ProviderInfo {
	return p.info
}

func (p *stubOIDCProvider) AuthCodeURL(state, nonce, codeVerifier string) string {
	p.lastState = state
	p.lastNonce = nonce
	p.lastPKCE = codeVerifier
	q := url.Values{}
	q.Set("state", state)
	q.Set("nonce", nonce)
	return "https://accounts.google.com/o/oauth2/v2/auth?" + q.Encode()
}

func (p *stubOIDCProvider) ExchangeAndVerify(_ context.Context, _, codeVerifier, expectedNonce string) (identity.OIDCClaims, error) {
	if p.err != nil {
		return identity.OIDCClaims{}, p.err
	}
	if codeVerifier != p.lastPKCE || expectedNonce != p.lastNonce {
		return identity.OIDCClaims{}, identity.ErrOIDCExchangeFailed
	}
	return p.claims, nil
}

var (
	otpRegex        = regexp.MustCompile(`code is: (\d{6})`)
	magicTokenRegex = regexp.MustCompile(`token=([A-Za-z0-9_-]+)`)
)

func newTestIdentityService(t *testing.T, providers ...identity.OIDCProvider) (*identity.Service, *spyMailer, *auth.TokenManager) {
	t.Helper()
	tm, err := auth.NewTokenManager("identity-test-secret-32-bytes-min!", "c3-test", 15*time.Minute)
	require.NoError(t, err)
	mail := &spyMailer{}
	svc := identity.NewService(
		identity.NewMemoryRepository(),
		tm,
		mail,
		providers,
		identity.ServiceConfig{
			PublicBaseURL:          "https://c3-api.example.com",
			PasswordlessTTL:        10 * time.Minute,
			PasswordlessMaxAttempt: 3,
			OIDCStateTTL:           10 * time.Minute,
			RefreshTokenTTL:        24 * time.Hour,
			AllowedRedirectOrigins: []string{"https://app.example.com"},
		},
		zap.NewNop(),
	)
	return svc, mail, tm
}

func TestServicePasswordlessOTPAndMagicLink(t *testing.T) {
	ctx := context.Background()
	svc, mail, tm := newTestIdentityService(t)

	// 1. Invalid email rejected.
	require.ErrorIs(t, svc.StartPasswordless(ctx, "not-an-email"), identity.ErrInvalidEmail)

	// 2. Start Passwordless -> dispatches OTP + Magic Link.
	require.NoError(t, svc.StartPasswordless(ctx, "  Alice@Example.com "))
	msg := mail.last()
	assert.Equal(t, "alice@example.com", msg.To)
	otpMatch := otpRegex.FindStringSubmatch(msg.TextBody)
	require.Len(t, otpMatch, 2)
	otpCode := otpMatch[1]

	// 3. Wrong OTP increments attempts; reaching max_attempts locks out challenge.
	_, err := svc.VerifyPasswordlessOTP(ctx, "alice@example.com", "000000")
	require.ErrorIs(t, err, identity.ErrInvalidOTPCode)
	_, err = svc.VerifyPasswordlessOTP(ctx, "alice@example.com", "000001")
	require.ErrorIs(t, err, identity.ErrInvalidOTPCode)
	_, err = svc.VerifyPasswordlessOTP(ctx, "alice@example.com", "000002")
	require.ErrorIs(t, err, identity.ErrTooManyAttempts)
	// Even the real code is rejected after attempt lockout.
	_, err = svc.VerifyPasswordlessOTP(ctx, "alice@example.com", otpCode)
	require.ErrorIs(t, err, identity.ErrTooManyAttempts)

	// 4. Fresh challenge succeeds with OTP and cannot be replayed.
	require.NoError(t, svc.StartPasswordless(ctx, "alice@example.com"))
	otp2 := otpRegex.FindStringSubmatch(mail.last().TextBody)[1]

	pair, err := svc.VerifyPasswordlessOTP(ctx, "alice@example.com", otp2)
	require.NoError(t, err)
	assert.Equal(t, "Bearer", pair.TokenType)
	assert.Equal(t, "alice@example.com", pair.User.Email)
	assert.NotNil(t, pair.User.EmailVerifiedAt)
	assert.NotEmpty(t, pair.RefreshToken)

	claims, err := tm.Parse(pair.AccessToken)
	require.NoError(t, err)
	assert.Equal(t, pair.User.ID.String(), claims.Subject)

	// Replaying the consumed OTP fails.
	_, err = svc.VerifyPasswordlessOTP(ctx, "alice@example.com", otp2)
	require.ErrorIs(t, err, identity.ErrInvalidOTPCode)

	// 5. Magic link verification succeeds once and preserves the same user account.
	require.NoError(t, svc.StartPasswordless(ctx, "alice@example.com"))
	magicMatch := magicTokenRegex.FindStringSubmatch(mail.last().TextBody)
	require.Len(t, magicMatch, 2)
	magicToken := magicMatch[1]

	pairMagic, err := svc.VerifyMagicLink(ctx, magicToken)
	require.NoError(t, err)
	assert.Equal(t, pair.User.ID, pairMagic.User.ID)

	// Replaying consumed magic token fails.
	_, err = svc.VerifyMagicLink(ctx, magicToken)
	require.ErrorIs(t, err, identity.ErrInvalidMagicToken)
}

func TestServiceOIDCLoginAccountLinkingAndSecurityGuards(t *testing.T) {
	ctx := context.Background()
	googleStub := &stubOIDCProvider{
		info: identity.ProviderInfo{
			Name:        "google",
			DisplayName: "Google",
			Issuer:      identity.GoogleIssuerURL,
		},
		claims: identity.OIDCClaims{
			Subject:       "google-sub-12345",
			Email:         "alice@example.com",
			EmailVerified: true,
			DisplayName:   "Alice Nguyen",
		},
	}
	svc, mail, _ := newTestIdentityService(t, googleStub)

	// 1. Seed user via Passwordless first to verify seamless account linking with Google.
	require.NoError(t, svc.StartPasswordless(ctx, "alice@example.com"))
	magic := magicTokenRegex.FindStringSubmatch(mail.last().TextBody)[1]
	pwPair, err := svc.VerifyMagicLink(ctx, magic)
	require.NoError(t, err)

	// 2. Unknown provider -> ErrProviderNotConfigured.
	_, err = svc.StartOIDC(ctx, "github", "")
	require.ErrorIs(t, err, identity.ErrProviderNotConfigured)

	// 3. Disallowed redirect_to -> ErrInvalidRedirectTarget (open redirect defense).
	_, err = svc.StartOIDC(ctx, "google", "https://evil.example.org/steal")
	require.ErrorIs(t, err, identity.ErrInvalidRedirectTarget)

	// 4. Valid start with allowed redirect_to returns auth URL with state + nonce.
	authURL, err := svc.StartOIDC(ctx, "google", "https://app.example.com/callback")
	require.NoError(t, err)
	assert.Contains(t, authURL, "https://accounts.google.com/o/oauth2/v2/auth")
	assert.NotEmpty(t, googleStub.lastState)
	assert.NotEmpty(t, googleStub.lastPKCE)

	// 5. Complete OIDC links Google identity to the SAME Alice user!
	oidcPair, redirectTo, err := svc.CompleteOIDC(ctx, "google", googleStub.lastState, "auth-code-ok")
	require.NoError(t, err)
	assert.Equal(t, "https://app.example.com/callback", redirectTo)
	assert.Equal(t, pwPair.User.ID, oidcPair.User.ID)
	assert.Equal(t, "Alice Nguyen", oidcPair.User.DisplayName)

	prof, err := svc.GetProfile(ctx, oidcPair.User.ID)
	require.NoError(t, err)
	require.Len(t, prof.Identities, 1)
	assert.Equal(t, "google", prof.Identities[0].Provider)
	assert.Equal(t, "google-sub-12345", prof.Identities[0].ProviderSubject)

	// 6. Replaying the same OIDC state fails (CSRF + replay protection).
	_, _, err = svc.CompleteOIDC(ctx, "google", googleStub.lastState, "auth-code-ok")
	require.ErrorIs(t, err, identity.ErrInvalidOIDCState)

	// 7. Unverified OIDC email is rejected (prevents account takeover).
	googleStub.claims.EmailVerified = false
	_, err = svc.StartOIDC(ctx, "google", "")
	require.NoError(t, err)
	_, _, err = svc.CompleteOIDC(ctx, "google", googleStub.lastState, "auth-code-ok")
	require.ErrorIs(t, err, identity.ErrUnverifiedOIDCEmail)
}

func TestServiceRefreshTokenRotationReuseDetectionAndLogout(t *testing.T) {
	ctx := context.Background()
	svc, mail, _ := newTestIdentityService(t)

	require.NoError(t, svc.StartPasswordless(ctx, "bob@example.com"))
	magic := magicTokenRegex.FindStringSubmatch(mail.last().TextBody)[1]
	pair1, err := svc.VerifyMagicLink(ctx, magic)
	require.NoError(t, err)

	// 1. Valid rotation produces a brand-new refresh token.
	pair2, err := svc.Refresh(ctx, pair1.RefreshToken)
	require.NoError(t, err)
	assert.NotEqual(t, pair1.RefreshToken, pair2.RefreshToken)
	assert.Equal(t, pair1.User.ID, pair2.User.ID)

	// 2. RFC 9700 reuse detection: replaying pair1 revokes the ENTIRE family (including pair2!).
	_, err = svc.Refresh(ctx, pair1.RefreshToken)
	require.ErrorIs(t, err, identity.ErrRefreshTokenReused)

	_, err = svc.Refresh(ctx, pair2.RefreshToken)
	require.ErrorIs(t, err, identity.ErrRefreshTokenReused)

	// 3. Logout revokes an active session family cleanly.
	require.NoError(t, svc.StartPasswordless(ctx, "bob@example.com"))
	magic2 := magicTokenRegex.FindStringSubmatch(mail.last().TextBody)[1]
	pair3, err := svc.VerifyMagicLink(ctx, magic2)
	require.NoError(t, err)

	require.NoError(t, svc.Logout(ctx, pair3.RefreshToken))
	_, err = svc.Refresh(ctx, pair3.RefreshToken)
	require.ErrorIs(t, err, identity.ErrRefreshTokenReused)
}
