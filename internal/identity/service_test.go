package identity_test

import (
	"context"
	"net/url"
	"regexp"
	"strings"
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

func (m *spyMailer) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.messages)
}

func (m *spyMailer) last() mailer.Message {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.messages[len(m.messages)-1]
}

type stubOIDCProvider struct {
	info           identity.ProviderInfo
	claims         identity.OIDCClaims
	trustEmailLink bool
	err            error
	lastState      string
	lastNonce      string
	lastPKCE       string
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

func (p *stubOIDCProvider) TrustsEmailForAutoLinking(claims identity.OIDCClaims) bool {
	return p.trustEmailLink && claims.EmailVerified
}

var (
	otpRegex        = regexp.MustCompile(`code is: (\d{6})`)
	magicTokenRegex = regexp.MustCompile(`token=([A-Za-z0-9_-]+)`)
)

func wrongOTP(actual string, offset int) string {
	first := int(actual[0]-'0'+byte(offset)) % 10
	return string(rune('0'+first)) + actual[1:]
}

func newTestIdentityService(t *testing.T, cooldown time.Duration, providers ...identity.OIDCProvider) (*identity.Service, *spyMailer, *auth.TokenManager) {
	t.Helper()
	tm, err := auth.NewTokenManager("identity-test-secret-32-bytes-min!", "c3-test", 15*time.Minute)
	require.NoError(t, err)
	mail := &spyMailer{}
	svc, err := identity.NewService(
		identity.NewMemoryRepository(),
		tm,
		mail,
		providers,
		identity.ServiceConfig{
			FrontendBaseURL:            "https://app.example.com",
			OTPSecret:                  "identity-test-secret-32-bytes-min!",
			PasswordlessTTL:            10 * time.Minute,
			PasswordlessMaxAttempt:     3,
			PasswordlessResendCooldown: cooldown,
			OIDCStateTTL:               10 * time.Minute,
			RefreshTokenTTL:            24 * time.Hour,
			AllowedRedirectOrigins:     []string{"https://app.example.com"},
		},
		zap.NewNop(),
	)
	require.NoError(t, err)
	return svc, mail, tm
}

func TestServicePasswordlessOTPAndMagicLink(t *testing.T) {
	ctx := context.Background()
	svc, mail, tm := newTestIdentityService(t, 0)

	// 1. Invalid email rejected.
	require.ErrorIs(t, svc.StartPasswordless(ctx, "not-an-email"), identity.ErrInvalidEmail)

	// 2. Start Passwordless -> dispatches OTP + Magic Link pointing to FrontendBaseURL (not API host)
	//    and keeps plaintext OTP out of Subject.
	require.NoError(t, svc.StartPasswordless(ctx, "  Alice@Example.com "))
	msg := mail.last()
	assert.Equal(t, "alice@example.com", msg.To)
	assert.Contains(t, msg.TextBody, "https://app.example.com/auth/magic?token=")
	otpMatch := otpRegex.FindStringSubmatch(msg.TextBody)
	require.Len(t, otpMatch, 2)
	otpCode := otpMatch[1]
	assert.NotContains(t, msg.Subject, otpCode)

	// 3. Deterministic wrong OTPs increment attempts; reaching max_attempts locks out challenge.
	_, err := svc.VerifyPasswordlessOTP(ctx, "alice@example.com", wrongOTP(otpCode, 1))
	require.ErrorIs(t, err, identity.ErrInvalidOTPCode)
	_, err = svc.VerifyPasswordlessOTP(ctx, "alice@example.com", wrongOTP(otpCode, 2))
	require.ErrorIs(t, err, identity.ErrInvalidOTPCode)
	_, err = svc.VerifyPasswordlessOTP(ctx, "alice@example.com", wrongOTP(otpCode, 3))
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

	_, err = svc.VerifyPasswordlessOTP(ctx, "alice@example.com", otp2)
	require.ErrorIs(t, err, identity.ErrInvalidOTPCode)

	// 5. Magic link verification succeeds once and preserves the same user account.
	require.NoError(t, svc.StartPasswordless(ctx, "alice@example.com"))
	magicToken := magicTokenRegex.FindStringSubmatch(mail.last().TextBody)[1]

	pairMagic, err := svc.VerifyMagicLink(ctx, magicToken)
	require.NoError(t, err)
	assert.Equal(t, pair.User.ID, pairMagic.User.ID)

	_, err = svc.VerifyMagicLink(ctx, magicToken)
	require.ErrorIs(t, err, identity.ErrInvalidMagicToken)

	// 6. Per-email resend cooldown suppresses duplicate emails and protects active OTP from DoS invalidation.
	svcCD, mailCD, _ := newTestIdentityService(t, time.Minute)
	require.NoError(t, svcCD.StartPasswordless(ctx, "victim@example.com"))
	firstOTP := otpRegex.FindStringSubmatch(mailCD.last().TextBody)[1]
	require.Equal(t, 1, mailCD.count())

	require.NoError(t, svcCD.StartPasswordless(ctx, "victim@example.com"))
	assert.Equal(t, 1, mailCD.count(), "cooldown must suppress duplicate dispatch")
	_, err = svcCD.VerifyPasswordlessOTP(ctx, "victim@example.com", firstOTP)
	require.NoError(t, err, "suppressed resend must not invalidate victim's active OTP")
}

func TestServiceOIDCLoginAccountLinkingAndSecurityGuards(t *testing.T) {
	ctx := context.Background()
	googleStub := &stubOIDCProvider{
		info: identity.ProviderInfo{
			Name:        "google",
			DisplayName: "Google",
			Issuer:      identity.GoogleIssuerURL,
		},
		trustEmailLink: true,
		claims: identity.OIDCClaims{
			Issuer:        identity.GoogleIssuerURL,
			Subject:       "google-sub-12345",
			Email:         "alice@gmail.com",
			EmailVerified: true,
			DisplayName:   "Alice Nguyen",
		},
	}
	untrustedStub := &stubOIDCProvider{
		info: identity.ProviderInfo{
			Name:        "custom",
			DisplayName: "Custom",
			Issuer:      "https://idp.untrusted.example",
		},
		trustEmailLink: false,
		claims: identity.OIDCClaims{
			Issuer:        "https://idp.untrusted.example",
			Subject:       "custom-sub-999",
			Email:         "alice@gmail.com",
			EmailVerified: true,
			DisplayName:   "Untrusted Alice",
		},
	}
	svc, mail, _ := newTestIdentityService(t, 0, googleStub, untrustedStub)

	// 1. Seed user via Passwordless first.
	require.NoError(t, svc.StartPasswordless(ctx, "alice@gmail.com"))
	magic := magicTokenRegex.FindStringSubmatch(mail.last().TextBody)[1]
	pwPair, err := svc.VerifyMagicLink(ctx, magic)
	require.NoError(t, err)

	// 2. Unknown provider & open-redirect defenses (including userinfo bypass).
	_, err = svc.StartOIDC(ctx, "github", "")
	require.ErrorIs(t, err, identity.ErrProviderNotConfigured)

	for _, badRedirect := range []string{
		"https://evil.example.org/steal",
		"https://evil.com@app.example.com/callback",
		"https://app.example.com/ok\r\nX-Injected: 1",
	} {
		_, err = svc.StartOIDC(ctx, "google", badRedirect)
		require.ErrorIs(t, err, identity.ErrInvalidRedirectTarget, "should reject %q", badRedirect)
	}

	// 3. Untrusted IdP cannot silently auto-link onto an existing email account -> 409 Conflict.
	untrustedStart, err := svc.StartOIDC(ctx, "custom", "")
	require.NoError(t, err)
	_, err = svc.CompleteOIDC(ctx, "custom", untrustedStub.lastState, "code-1", "", untrustedStart.BrowserBindingCookie)
	require.ErrorIs(t, err, identity.ErrEmailLinkRequiresVerification)

	// 4. Browser cookie binding mismatch (Login CSRF attack) is rejected even with valid state!
	startRes, err := svc.StartOIDC(ctx, "google", "https://app.example.com/callback")
	require.NoError(t, err)
	assert.Contains(t, startRes.AuthorizationURL, "https://accounts.google.com/o/oauth2/v2/auth")
	_, err = svc.CompleteOIDC(ctx, "google", googleStub.lastState, "auth-code-ok", "", "wrong-browser-cookie")
	require.ErrorIs(t, err, identity.ErrInvalidOIDCState)

	// 5. Valid start + matching browser binding cookie -> redirects with 60s single-use exchange code (no tokens in URL!).
	startRes2, err := svc.StartOIDC(ctx, "google", "https://app.example.com/callback")
	require.NoError(t, err)
	cbRes, err := svc.CompleteOIDC(ctx, "google", googleStub.lastState, "auth-code-ok", "", startRes2.BrowserBindingCookie)
	require.NoError(t, err)
	require.Nil(t, cbRes.TokenPair)
	require.True(t, strings.HasPrefix(cbRes.RedirectURL, "https://app.example.com/callback?code="))

	parsedRedirect, err := url.Parse(cbRes.RedirectURL)
	require.NoError(t, err)
	exchangeCode := parsedRedirect.Query().Get("code")
	require.NotEmpty(t, exchangeCode)

	// Exchange requires matching browser binding cookie (extends Login CSRF protection to SPA handoff).
	_, err = svc.ExchangeOIDCCode(ctx, exchangeCode, "wrong-browser-cookie")
	require.ErrorIs(t, err, identity.ErrInvalidExchangeCode)

	// Re-start for valid exchange with matching browser binding cookie.
	startRes2b, err := svc.StartOIDC(ctx, "google", "https://app.example.com/callback")
	require.NoError(t, err)
	cbRes2b, err := svc.CompleteOIDC(ctx, "google", googleStub.lastState, "auth-code-ok", "", startRes2b.BrowserBindingCookie)
	require.NoError(t, err)
	parsedRedirect2b, err := url.Parse(cbRes2b.RedirectURL)
	require.NoError(t, err)
	exchangeCode2b := parsedRedirect2b.Query().Get("code")

	oidcPair, err := svc.ExchangeOIDCCode(ctx, exchangeCode2b, startRes2b.BrowserBindingCookie)
	require.NoError(t, err)
	assert.Equal(t, pwPair.User.ID, oidcPair.User.ID)
	assert.Equal(t, "Alice Nguyen", oidcPair.User.DisplayName)

	// Exchange code is strictly single-use.
	_, err = svc.ExchangeOIDCCode(ctx, exchangeCode2b, startRes2b.BrowserBindingCookie)
	require.ErrorIs(t, err, identity.ErrInvalidExchangeCode)

	prof, err := svc.GetProfile(ctx, oidcPair.User.ID)
	require.NoError(t, err)
	require.Len(t, prof.Identities, 1)
	assert.Equal(t, identity.GoogleIssuerURL, prof.Identities[0].Issuer)
	assert.Equal(t, "google-sub-12345", prof.Identities[0].ProviderSubject)

	// 6. Pre-account hijacking defense (BOTH Passwordless AND Trusted Google OIDC):
	//    6a. Untrusted IdP signs in FIRST for victim@corp.com -> Passwordless deletes unverified
	//        account and assigns a brand-new user_id (isolating even unexpired attacker JWTs!).
	untrustedStub.claims.Subject = "attacker-sub-prehijack"
	untrustedStub.claims.Email = "victim@corp.com"
	attStart, err := svc.StartOIDC(ctx, "custom", "")
	require.NoError(t, err)
	attCB, err := svc.CompleteOIDC(ctx, "custom", untrustedStub.lastState, "code-att", "", attStart.BrowserBindingCookie)
	require.NoError(t, err)
	require.NotNil(t, attCB.TokenPair)
	assert.Nil(t, attCB.TokenPair.User.EmailVerifiedAt)

	require.NoError(t, svc.StartPasswordless(ctx, "victim@corp.com"))
	victimMagic := magicTokenRegex.FindStringSubmatch(mail.last().TextBody)[1]
	victimPair, err := svc.VerifyMagicLink(ctx, victimMagic)
	require.NoError(t, err)
	assert.NotNil(t, victimPair.User.EmailVerifiedAt)
	assert.NotEqual(t, attCB.TokenPair.User.ID, victimPair.User.ID, "verified owner must get a brand-new isolated user_id")

	victimProf, err := svc.GetProfile(ctx, victimPair.User.ID)
	require.NoError(t, err)
	assert.Empty(t, victimProf.Identities, "untrusted pre-hijack identity must be removed")

	_, err = svc.Refresh(ctx, attCB.TokenPair.RefreshToken)
	require.ErrorIs(t, err, identity.ErrInvalidRefreshToken, "attacker refresh session must be removed")

	//    6b. Untrusted IdP signs in FIRST for victim2@gmail.com -> Trusted Google OIDC deletes
	//        unverified account, assigns a brand-new user_id, keeps ONLY Google identity, and
	//        invalidates attacker's refresh token.
	untrustedStub.claims.Subject = "attacker-sub-prehijack-google"
	untrustedStub.claims.Email = "victim2@gmail.com"
	attStart2, err := svc.StartOIDC(ctx, "custom", "")
	require.NoError(t, err)
	attCB2, err := svc.CompleteOIDC(ctx, "custom", untrustedStub.lastState, "code-att2", "", attStart2.BrowserBindingCookie)
	require.NoError(t, err)
	require.NotNil(t, attCB2.TokenPair)

	googleStub.claims.Subject = "google-sub-victim2"
	googleStub.claims.Email = "victim2@gmail.com"
	googleStub.claims.EmailVerified = true
	vicStart2, err := svc.StartOIDC(ctx, "google", "")
	require.NoError(t, err)
	vicCB2, err := svc.CompleteOIDC(ctx, "google", googleStub.lastState, "code-vic2", "", vicStart2.BrowserBindingCookie)
	require.NoError(t, err)
	require.NotNil(t, vicCB2.TokenPair)
	assert.NotEqual(t, attCB2.TokenPair.User.ID, vicCB2.TokenPair.User.ID, "trusted OIDC must issue a brand-new isolated user_id")

	vicProf2, err := svc.GetProfile(ctx, vicCB2.TokenPair.User.ID)
	require.NoError(t, err)
	require.Len(t, vicProf2.Identities, 1)
	assert.Equal(t, identity.GoogleIssuerURL, vicProf2.Identities[0].Issuer)

	_, err = svc.Refresh(ctx, attCB2.TokenPair.RefreshToken)
	require.ErrorIs(t, err, identity.ErrInvalidRefreshToken)

	// 7. Unverified OIDC email is rejected.
	googleStub.claims.EmailVerified = false
	startRes3, err := svc.StartOIDC(ctx, "google", "")
	require.NoError(t, err)
	_, err = svc.CompleteOIDC(ctx, "google", googleStub.lastState, "auth-code-ok", "", startRes3.BrowserBindingCookie)
	require.ErrorIs(t, err, identity.ErrUnverifiedOIDCEmail)
}

func TestServiceRefreshTokenRotationReuseDetectionAndLogout(t *testing.T) {
	ctx := context.Background()
	svc, mail, _ := newTestIdentityService(t, 0)

	require.NoError(t, svc.StartPasswordless(ctx, "bob@example.com"))
	magic := magicTokenRegex.FindStringSubmatch(mail.last().TextBody)[1]
	pair1, err := svc.VerifyMagicLink(ctx, magic)
	require.NoError(t, err)

	// 1. Valid rotation produces a brand-new refresh token.
	pair2, err := svc.Refresh(ctx, pair1.RefreshToken)
	require.NoError(t, err)
	assert.NotEqual(t, pair1.RefreshToken, pair2.RefreshToken)
	assert.Equal(t, pair1.User.ID, pair2.User.ID)

	// 2. RFC 9700 reuse detection: replaying rotated pair1 revokes the ENTIRE family (including pair2!).
	_, err = svc.Refresh(ctx, pair1.RefreshToken)
	require.ErrorIs(t, err, identity.ErrRefreshTokenReused)

	// pair2 was revoked by family revocation (not rotated itself) -> ErrInvalidRefreshToken.
	_, err = svc.Refresh(ctx, pair2.RefreshToken)
	require.ErrorIs(t, err, identity.ErrInvalidRefreshToken)

	// 3. Clean logout revokes session family without raising a false reuse compromise error.
	require.NoError(t, svc.StartPasswordless(ctx, "bob@example.com"))
	magic2 := magicTokenRegex.FindStringSubmatch(mail.last().TextBody)[1]
	pair3, err := svc.VerifyMagicLink(ctx, magic2)
	require.NoError(t, err)

	require.NoError(t, svc.Logout(ctx, pair3.RefreshToken))
	_, err = svc.Refresh(ctx, pair3.RefreshToken)
	require.ErrorIs(t, err, identity.ErrInvalidRefreshToken)
}
