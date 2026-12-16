package identity

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"net/mail"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"github.com/tinwritescode/C3/internal/platform/mailer"
)

const oidcExchangeCodeTTL = 60 * time.Second

// TokenIssuer is the narrow seam Service needs to mint short-lived access JWTs.
// *auth.TokenManager satisfies this interface automatically without coupling
// identity.Service to golang-jwt or echo-jwt.
type TokenIssuer interface {
	Issue(userID, role string) (accessToken string, expiresIn int64, err error)
}

// ServiceConfig tunes lifetimes, retry caps, OTP HMAC secret, and allowed OIDC redirect origins.
type ServiceConfig struct {
	FrontendBaseURL            string
	OTPSecret                  string
	PasswordlessTTL            time.Duration
	PasswordlessMaxAttempt     int32
	PasswordlessResendCooldown time.Duration
	OIDCStateTTL               time.Duration
	RefreshTokenTTL            time.Duration
	AllowedRedirectOrigins     []string
}

// Service owns all identity business rules (Passwordless OTP + Magic Link,
// OIDC Authorization Code + PKCE S256 + browser cookie binding, account linking,
// and RFC 9700 Refresh Token rotation).
// Zero Echo, Huma, net/http, JWT, or pgx imports!
type Service struct {
	repo      Repository
	tokens    TokenIssuer
	mail      mailer.Sender
	providers map[string]OIDCProvider
	otpKey    []byte
	cfg       ServiceConfig
	log       *zap.Logger
	now       func() time.Time
}

// NewService wires explicit dependencies for the identity domain and validates
// that no two OIDC providers share the same name.
func NewService(
	repo Repository,
	tokens TokenIssuer,
	mail mailer.Sender,
	providers []OIDCProvider,
	cfg ServiceConfig,
	log *zap.Logger,
) (*Service, error) {
	if log == nil {
		log = zap.NewNop()
	}
	if cfg.PasswordlessTTL <= 0 {
		cfg.PasswordlessTTL = 10 * time.Minute
	}
	if cfg.PasswordlessMaxAttempt <= 0 {
		cfg.PasswordlessMaxAttempt = 5
	}
	if cfg.PasswordlessResendCooldown < 0 {
		cfg.PasswordlessResendCooldown = 0
	}
	if cfg.OIDCStateTTL <= 0 {
		cfg.OIDCStateTTL = 10 * time.Minute
	}
	if cfg.RefreshTokenTTL <= 0 {
		cfg.RefreshTokenTTL = 30 * 24 * time.Hour
	}
	cfg.FrontendBaseURL = strings.TrimRight(strings.TrimSpace(cfg.FrontendBaseURL), "/")
	if cfg.FrontendBaseURL == "" {
		cfg.FrontendBaseURL = "http://localhost:4321"
	}

	// Derive a domain-separated 256-bit HMAC key for 6-digit OTP hashing so DB read
	// exposure cannot offline-crack the 10^6 OTP space.
	otpSecret := cfg.OTPSecret
	if otpSecret == "" {
		return nil, errors.New("identity OTPSecret must not be empty")
	}
	keyMac := sha256.Sum256([]byte("c3-identity-otp-hmac-v1:" + otpSecret))

	provMap := make(map[string]OIDCProvider, len(providers))
	for _, p := range providers {
		if p == nil {
			continue
		}
		name := strings.ToLower(strings.TrimSpace(p.Info().Name))
		if name == "" {
			continue
		}
		if _, dup := provMap[name]; dup {
			return nil, fmt.Errorf("%w: %s", ErrDuplicateProvider, name)
		}
		provMap[name] = p
	}

	return &Service{
		repo:      repo,
		tokens:    tokens,
		mail:      mail,
		providers: provMap,
		otpKey:    keyMac[:],
		cfg:       cfg,
		log:       log,
		now:       func() time.Time { return time.Now().UTC() },
	}, nil
}

// ListProviders returns metadata for every configured OIDC provider sorted by name.
func (s *Service) ListProviders() []ProviderInfo {
	out := make([]ProviderInfo, 0, len(s.providers))
	for _, p := range s.providers {
		out = append(out, p.Info())
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Name < out[j].Name
	})
	return out
}

// StartPasswordless creates a single-use unified Passwordless challenge (6-digit OTP
// + 256-bit Magic Link token), stores only keyed HMAC / SHA-256 hashes in the repository,
// enforces a per-email resend cooldown (silently returning nil for anti-enumeration),
// and dispatches the email through the configured mailer.Sender seam.
func (s *Service) StartPasswordless(ctx context.Context, rawEmail string) error {
	email, err := normalizeEmail(rawEmail)
	if err != nil {
		return err
	}

	otpCode, err := generateNumericOTP(6)
	if err != nil {
		return fmt.Errorf("generate otp code: %w", err)
	}
	magicToken, err := generateRandomToken(32)
	if err != nil {
		return fmt.Errorf("generate magic token: %w", err)
	}

	now := s.now()
	challengeID := uuid.New()
	ch := AuthChallenge{
		ID:             challengeID,
		Email:          email,
		OTPHash:        s.hashOTP(challengeID, email, otpCode),
		MagicTokenHash: sha256Hex(magicToken),
		MaxAttempts:    s.cfg.PasswordlessMaxAttempt,
		ExpiresAt:      now.Add(s.cfg.PasswordlessTTL),
		CreatedAt:      now,
	}
	if err := s.repo.CreateAuthChallenge(ctx, ch, s.cfg.PasswordlessResendCooldown); err != nil {
		if errors.Is(err, ErrResendCooldown) {
			// Preserve anti-enumeration and protect victim's active OTP from DoS invalidation.
			s.log.Info("passwordless resend suppressed by cooldown")
			return nil
		}
		return err
	}

	magicLink := fmt.Sprintf("%s/auth/magic?token=%s", s.cfg.FrontendBaseURL, url.QueryEscape(magicToken))
	mins := int(s.cfg.PasswordlessTTL.Minutes())
	if mins < 1 {
		mins = 1
	}

	textBody := fmt.Sprintf(
		"Your C3 sign-in code is: %s\n\nOr open your one-time magic link:\n%s\n\nThis code expires in %d minutes and can only be used once.",
		otpCode, magicLink, mins,
	)
	htmlBody := fmt.Sprintf(
		"<p>Your C3 sign-in code is: <strong>%s</strong></p><p>Or open your one-time sign-in link: <a href=\"%s\">Sign in to C3</a></p><p>Expires in %d minutes.</p>",
		otpCode, magicLink, mins,
	)

	// Keep plaintext OTP out of Subject so lock screens and MTA headers never expose it.
	if err := s.mail.Send(ctx, mailer.Message{
		To:       email,
		Subject:  "Your C3 sign-in code",
		TextBody: textBody,
		HTMLBody: htmlBody,
	}); err != nil {
		// Best-effort rollback so an immediate retry after a transient mail failure isn't blocked by cooldown.
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		_ = s.repo.DeleteAuthChallenge(cleanupCtx, ch.ID)
		return fmt.Errorf("dispatch passwordless email: %w", err)
	}

	s.log.Info("passwordless challenge issued",
		zap.String("challenge_id", ch.ID.String()),
	)
	return nil
}

// VerifyPasswordlessOTP atomically locks and validates the active 6-digit OTP for rawEmail,
// enforces attempt limits and expiry inside one transaction (zero TOCTOU race), upserts the
// verified user, and mints a fresh TokenPair (access JWT + refresh token family).
func (s *Service) VerifyPasswordlessOTP(ctx context.Context, rawEmail, rawCode string) (TokenPair, error) {
	email, err := normalizeEmail(rawEmail)
	if err != nil {
		return TokenPair{}, err
	}
	code := strings.TrimSpace(rawCode)
	if len(code) != 6 {
		return TokenPair{}, ErrInvalidOTPCode
	}

	now := s.now()
	_, err = s.repo.VerifyAndConsumeOTP(ctx, email, func(ch AuthChallenge) bool {
		expected := s.hashOTP(ch.ID, ch.Email, code)
		return subtle.ConstantTimeCompare([]byte(ch.OTPHash), []byte(expected)) == 1
	}, now)
	if err != nil {
		return TokenPair{}, err
	}

	return s.completeEmailLogin(ctx, email, "", now)
}

// VerifyMagicLink atomically consumes a one-time magic token and issues a TokenPair.
func (s *Service) VerifyMagicLink(ctx context.Context, rawToken string) (TokenPair, error) {
	tok := strings.TrimSpace(rawToken)
	if len(tok) < 16 {
		return TokenPair{}, ErrInvalidMagicToken
	}

	now := s.now()
	ch, err := s.repo.ConsumeAuthChallengeByMagicHash(ctx, sha256Hex(tok), now)
	if err != nil {
		return TokenPair{}, err
	}
	return s.completeEmailLogin(ctx, ch.Email, "", now)
}

// StartOIDC generates single-use CSRF state, browser-binding cookie secret, OIDC nonce,
// and RFC 7636 PKCE S256 verifier, persists them server-side, and returns the provider's
// authorization URL alongside the cookie value for the handler to set.
func (s *Service) StartOIDC(ctx context.Context, providerName, redirectTo string) (StartOIDCResult, error) {
	provider, err := s.getProvider(providerName)
	if err != nil {
		return StartOIDCResult{}, err
	}
	if err := s.validateRedirectTarget(redirectTo); err != nil {
		return StartOIDCResult{}, err
	}

	state, err := generateRandomToken(32)
	if err != nil {
		return StartOIDCResult{}, fmt.Errorf("generate oidc state: %w", err)
	}
	browserBinding, err := generateRandomToken(32)
	if err != nil {
		return StartOIDCResult{}, fmt.Errorf("generate oidc browser binding: %w", err)
	}
	nonce, err := generateRandomToken(24)
	if err != nil {
		return StartOIDCResult{}, fmt.Errorf("generate oidc nonce: %w", err)
	}
	// RFC 7636 §4.1: PKCE code_verifier is 43–128 URL-safe characters (32 random bytes -> 43 base64url chars).
	pkceVerifier, err := generateRandomToken(32)
	if err != nil {
		return StartOIDCResult{}, fmt.Errorf("generate pkce verifier: %w", err)
	}

	now := s.now()
	if err := s.repo.SaveOIDCState(ctx, OIDCState{
		StateHash:          sha256Hex(state),
		Provider:           provider.Info().Name,
		BrowserBindingHash: sha256Hex(browserBinding),
		Nonce:              nonce,
		PKCEVerifier:       pkceVerifier,
		RedirectTo:         strings.TrimSpace(redirectTo),
		ExpiresAt:          now.Add(s.cfg.OIDCStateTTL),
		CreatedAt:          now,
	}); err != nil {
		return StartOIDCResult{}, err
	}

	return StartOIDCResult{
		AuthorizationURL:     provider.AuthCodeURL(state, nonce, pkceVerifier),
		BrowserBindingCookie: browserBinding,
	}, nil
}

// CompleteOIDC enforces browser cookie binding (RFC 9700 §2.1 Login CSRF defense),
// atomically consumes state, exchanges the authorization code with the PKCE verifier,
// verifies the signed OIDC ID Token and nonce, links or creates the user under the
// issuer trust policy, and either returns a TokenPair (API callback) or mints a 60s
// single-use exchange code appended to RedirectTo (SPA callback).
func (s *Service) CompleteOIDC(ctx context.Context, providerName, rawState, code, providerErr, rawBrowserBinding string) (OIDCCallbackResult, error) {
	provider, err := s.getProvider(providerName)
	if err != nil {
		return OIDCCallbackResult{}, err
	}
	state := strings.TrimSpace(rawState)
	binding := strings.TrimSpace(rawBrowserBinding)
	if state == "" || binding == "" {
		return OIDCCallbackResult{}, ErrInvalidOIDCState
	}

	now := s.now()
	savedState, err := s.repo.ConsumeOIDCState(ctx, sha256Hex(state), provider.Info().Name, now)
	if err != nil {
		return OIDCCallbackResult{}, err
	}

	// RFC 9700 §2.1 / §4.7.1: verify the browser completing the callback is the same browser that started it.
	if subtle.ConstantTimeCompare([]byte(savedState.BrowserBindingHash), []byte(sha256Hex(binding))) != 1 {
		return OIDCCallbackResult{}, ErrInvalidOIDCState
	}

	if strings.TrimSpace(providerErr) != "" {
		return OIDCCallbackResult{}, ErrOIDCAccessDenied
	}

	code = strings.TrimSpace(code)
	if code == "" {
		return OIDCCallbackResult{}, ErrOIDCExchangeFailed
	}

	claims, err := provider.ExchangeAndVerify(ctx, code, savedState.PKCEVerifier, savedState.Nonce)
	if err != nil {
		if errors.Is(err, ErrOIDCProviderUnavailable) {
			s.log.Error("oidc upstream provider unavailable",
				zap.String("provider", provider.Info().Name),
				zap.Error(err),
			)
			return OIDCCallbackResult{}, ErrOIDCProviderUnavailable
		}
		s.log.Warn("oidc exchange failed",
			zap.String("provider", provider.Info().Name),
			zap.Error(err),
		)
		return OIDCCallbackResult{}, ErrOIDCExchangeFailed
	}

	if strings.TrimSpace(claims.Subject) == "" || strings.TrimSpace(claims.Issuer) == "" {
		return OIDCCallbackResult{}, ErrOIDCExchangeFailed
	}

	email, err := normalizeEmail(claims.Email)
	if err != nil {
		return OIDCCallbackResult{}, ErrInvalidEmail
	}
	if !claims.EmailVerified {
		return OIDCCallbackResult{}, ErrUnverifiedOIDCEmail
	}

	candidate := newVerifiedUser(email, strings.TrimSpace(claims.DisplayName), now)
	ident := UserIdentity{
		ID:              uuid.New(),
		Provider:        provider.Info().Name,
		Issuer:          claims.Issuer,
		ProviderSubject: claims.Subject,
		Email:           email,
		CreatedAt:       now,
	}

	user, err := s.repo.ResolveOrCreateOIDCUser(ctx, candidate, ident, provider.TrustsEmailForAutoLinking(claims))
	if err != nil {
		return OIDCCallbackResult{}, err
	}

	s.log.Info("oidc login succeeded",
		zap.String("provider", provider.Info().Name),
		zap.String("user_id", user.ID.String()),
	)

	// When a validated SPA redirect_to was requested, never place tokens in the URL:
	// mint a 60s single-use exchange code that the SPA swaps via POST /api/v1/auth/oidc/exchange.
	if savedState.RedirectTo != "" {
		exchangeCode, err := generateRandomToken(32)
		if err != nil {
			return OIDCCallbackResult{}, fmt.Errorf("generate oidc exchange code: %w", err)
		}
		if err := s.repo.SaveOIDCExchangeCode(ctx, OIDCExchangeCode{
			CodeHash:           sha256Hex(exchangeCode),
			UserID:             user.ID,
			BrowserBindingHash: savedState.BrowserBindingHash,
			ExpiresAt:          now.Add(oidcExchangeCodeTTL),
			CreatedAt:          now,
		}); err != nil {
			return OIDCCallbackResult{}, err
		}
		redirectURL, err := appendQueryParam(savedState.RedirectTo, "code", exchangeCode)
		if err != nil {
			return OIDCCallbackResult{}, err
		}
		return OIDCCallbackResult{RedirectURL: redirectURL}, nil
	}

	pair, err := s.mintTokenPair(ctx, user, uuid.New(), now)
	if err != nil {
		return OIDCCallbackResult{}, err
	}
	return OIDCCallbackResult{TokenPair: &pair}, nil
}

// ExchangeOIDCCode atomically consumes a 60s single-use OIDC handoff code bound to
// rawBrowserBinding (extending RFC 9700 Login CSRF protection through the SPA handoff)
// and mints a TokenPair.
func (s *Service) ExchangeOIDCCode(ctx context.Context, rawCode, rawBrowserBinding string) (TokenPair, error) {
	code := strings.TrimSpace(rawCode)
	binding := strings.TrimSpace(rawBrowserBinding)
	if len(code) < 16 || binding == "" {
		return TokenPair{}, ErrInvalidExchangeCode
	}
	now := s.now()
	user, err := s.repo.ConsumeOIDCExchangeCode(ctx, sha256Hex(code), sha256Hex(binding), now)
	if err != nil {
		return TokenPair{}, err
	}
	return s.mintTokenPair(ctx, user, uuid.New(), now)
}

// Refresh rotates a valid single-use refresh token inside a family-serialized transaction.
// Replaying an already-rotated token revokes the entire session family (RFC 9700)
// and returns ErrRefreshTokenReused.
func (s *Service) Refresh(ctx context.Context, rawRefreshToken string) (TokenPair, error) {
	raw := strings.TrimSpace(rawRefreshToken)
	if len(raw) < 16 {
		return TokenPair{}, ErrInvalidRefreshToken
	}

	nextRaw, err := generateRandomToken(32)
	if err != nil {
		return TokenPair{}, fmt.Errorf("generate rotated refresh token: %w", err)
	}

	now := s.now()
	nextTok := RefreshToken{
		ID:        uuid.New(),
		TokenHash: sha256Hex(nextRaw),
		ExpiresAt: now.Add(s.cfg.RefreshTokenTTL),
		CreatedAt: now,
	}

	user, _, err := s.repo.RotateRefreshToken(ctx, sha256Hex(raw), nextTok, now)
	if err != nil {
		if errors.Is(err, ErrRefreshTokenReused) {
			s.log.Warn("refresh token reuse detected; family revoked")
		}
		return TokenPair{}, err
	}

	accessToken, expiresIn, err := s.tokens.Issue(user.ID.String(), user.Role)
	if err != nil {
		return TokenPair{}, fmt.Errorf("issue rotated access jwt: %w", err)
	}

	return TokenPair{
		AccessToken:  accessToken,
		TokenType:    "Bearer",
		ExpiresIn:    expiresIn,
		RefreshToken: nextRaw,
		User:         user,
	}, nil
}

// Logout revokes the entire refresh token family associated with rawRefreshToken.
func (s *Service) Logout(ctx context.Context, rawRefreshToken string) error {
	raw := strings.TrimSpace(rawRefreshToken)
	if raw == "" {
		return nil
	}
	return s.repo.RevokeRefreshTokenFamilyByHash(ctx, sha256Hex(raw), s.now())
}

// GetProfile loads the authenticated user record and all linked OIDC identities.
func (s *Service) GetProfile(ctx context.Context, userID uuid.UUID) (UserProfile, error) {
	u, err := s.repo.GetUserByID(ctx, userID)
	if err != nil {
		return UserProfile{}, err
	}
	identities, err := s.repo.ListUserIdentities(ctx, userID)
	if err != nil {
		return UserProfile{}, err
	}
	return UserProfile{
		User:       u,
		Identities: identities,
	}, nil
}

func (s *Service) completeEmailLogin(ctx context.Context, email, displayName string, now time.Time) (TokenPair, error) {
	user, err := s.repo.UpsertVerifiedEmailUser(ctx, newVerifiedUser(email, displayName, now), now)
	if err != nil {
		return TokenPair{}, err
	}
	return s.mintTokenPair(ctx, user, uuid.New(), now)
}

func newVerifiedUser(email, displayName string, now time.Time) User {
	verifiedAt := now
	return User{
		ID:              uuid.New(),
		Email:           email,
		DisplayName:     displayName,
		Role:            "member",
		EmailVerifiedAt: &verifiedAt,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
}

func (s *Service) mintTokenPair(ctx context.Context, user User, familyID uuid.UUID, now time.Time) (TokenPair, error) {
	rawRefresh, err := generateRandomToken(32)
	if err != nil {
		return TokenPair{}, fmt.Errorf("generate refresh token: %w", err)
	}
	if err := s.repo.CreateRefreshToken(ctx, RefreshToken{
		ID:        uuid.New(),
		FamilyID:  familyID,
		UserID:    user.ID,
		TokenHash: sha256Hex(rawRefresh),
		ExpiresAt: now.Add(s.cfg.RefreshTokenTTL),
		CreatedAt: now,
	}); err != nil {
		return TokenPair{}, err
	}

	accessToken, expiresIn, err := s.tokens.Issue(user.ID.String(), user.Role)
	if err != nil {
		return TokenPair{}, fmt.Errorf("issue access jwt: %w", err)
	}

	return TokenPair{
		AccessToken:  accessToken,
		TokenType:    "Bearer",
		ExpiresIn:    expiresIn,
		RefreshToken: rawRefresh,
		User:         user,
	}, nil
}

func (s *Service) getProvider(rawName string) (OIDCProvider, error) {
	name := strings.ToLower(strings.TrimSpace(rawName))
	p, ok := s.providers[name]
	if !ok {
		return nil, ErrProviderNotConfigured
	}
	return p, nil
}

func (s *Service) validateRedirectTarget(raw string) error {
	target := strings.TrimSpace(raw)
	if target == "" {
		return nil
	}
	if strings.ContainsAny(target, "\r\n") {
		return ErrInvalidRedirectTarget
	}
	parsed, err := url.Parse(target)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" || parsed.User != nil {
		return ErrInvalidRedirectTarget
	}
	origin := strings.ToLower(parsed.Scheme + "://" + parsed.Host)
	for _, allowed := range s.cfg.AllowedRedirectOrigins {
		if strings.ToLower(strings.TrimRight(strings.TrimSpace(allowed), "/")) == origin {
			return nil
		}
	}
	return ErrInvalidRedirectTarget
}

func (s *Service) hashOTP(challengeID uuid.UUID, email, code string) string {
	mac := hmac.New(sha256.New, s.otpKey)
	_, _ = mac.Write([]byte(challengeID.String()))
	_, _ = mac.Write([]byte{'\n'})
	_, _ = mac.Write([]byte(email))
	_, _ = mac.Write([]byte{'\n'})
	_, _ = mac.Write([]byte(code))
	return hex.EncodeToString(mac.Sum(nil))
}

func appendQueryParam(rawURL, key, val string) (string, error) {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return "", fmt.Errorf("parse redirect_to: %w", err)
	}
	q := parsed.Query()
	q.Set(key, val)
	parsed.RawQuery = q.Encode()
	return parsed.String(), nil
}

func normalizeEmail(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > 254 {
		return "", ErrInvalidEmail
	}
	addr, err := mail.ParseAddress(trimmed)
	if err != nil || addr.Address == "" || !strings.Contains(addr.Address, "@") {
		return "", ErrInvalidEmail
	}
	if !strings.EqualFold(addr.Address, trimmed) {
		return "", ErrInvalidEmail
	}
	return strings.ToLower(addr.Address), nil
}

func generateNumericOTP(digits int) (string, error) {
	maxVal := big.NewInt(1)
	ten := big.NewInt(10)
	for range digits {
		maxVal.Mul(maxVal, ten)
	}
	n, err := rand.Int(rand.Reader, maxVal)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%0*d", digits, n.Int64()), nil
}

func generateRandomToken(byteLen int) (string, error) {
	buf := make([]byte, byteLen)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

func sha256Hex(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}
