package identity

import (
	"context"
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

// TokenIssuer is the narrow seam Service needs to mint short-lived access JWTs.
// *auth.TokenManager satisfies this interface automatically without coupling
// identity.Service to golang-jwt or echo-jwt.
type TokenIssuer interface {
	Issue(userID, role string) (accessToken string, expiresIn int64, err error)
}

// ServiceConfig tunes lifetimes, retry caps, and allowed OIDC redirect origins.
type ServiceConfig struct {
	PublicBaseURL          string
	PasswordlessTTL        time.Duration
	PasswordlessMaxAttempt int32
	OIDCStateTTL           time.Duration
	RefreshTokenTTL        time.Duration
	AllowedRedirectOrigins []string
}

// Service owns all identity business rules (Passwordless OTP + Magic Link,
// OIDC Authorization Code + PKCE S256, account linking, and RFC 9700 Refresh Token rotation).
// Zero Echo, Huma, net/http, JWT, or pgx imports!
type Service struct {
	repo      Repository
	tokens    TokenIssuer
	mail      mailer.Sender
	providers map[string]OIDCProvider
	cfg       ServiceConfig
	log       *zap.Logger
	now       func() time.Time
}

// NewService wires explicit dependencies for the identity domain.
func NewService(
	repo Repository,
	tokens TokenIssuer,
	mail mailer.Sender,
	providers []OIDCProvider,
	cfg ServiceConfig,
	log *zap.Logger,
) *Service {
	if log == nil {
		log = zap.NewNop()
	}
	if cfg.PasswordlessTTL <= 0 {
		cfg.PasswordlessTTL = 10 * time.Minute
	}
	if cfg.PasswordlessMaxAttempt <= 0 {
		cfg.PasswordlessMaxAttempt = 5
	}
	if cfg.OIDCStateTTL <= 0 {
		cfg.OIDCStateTTL = 10 * time.Minute
	}
	if cfg.RefreshTokenTTL <= 0 {
		cfg.RefreshTokenTTL = 30 * 24 * time.Hour
	}
	cfg.PublicBaseURL = strings.TrimRight(strings.TrimSpace(cfg.PublicBaseURL), "/")
	if cfg.PublicBaseURL == "" {
		cfg.PublicBaseURL = "http://localhost:8080"
	}

	provMap := make(map[string]OIDCProvider, len(providers))
	for _, p := range providers {
		if p == nil {
			continue
		}
		info := p.Info()
		if name := strings.ToLower(strings.TrimSpace(info.Name)); name != "" {
			provMap[name] = p
		}
	}

	return &Service{
		repo:      repo,
		tokens:    tokens,
		mail:      mail,
		providers: provMap,
		cfg:       cfg,
		log:       log,
		now:       func() time.Time { return time.Now().UTC() },
	}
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
// + 256-bit Magic Link token), stores only SHA-256 hashes in the repository, and
// dispatches the email through the configured mailer.Sender seam.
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
	ch := AuthChallenge{
		ID:             uuid.New(),
		Email:          email,
		OTPHash:        hashOTP(email, otpCode),
		MagicTokenHash: sha256Hex(magicToken),
		MaxAttempts:    s.cfg.PasswordlessMaxAttempt,
		ExpiresAt:      now.Add(s.cfg.PasswordlessTTL),
		CreatedAt:      now,
	}
	if err := s.repo.CreateAuthChallenge(ctx, ch); err != nil {
		return err
	}

	magicLink := fmt.Sprintf("%s/auth/magic?token=%s", s.cfg.PublicBaseURL, url.QueryEscape(magicToken))
	mins := int(s.cfg.PasswordlessTTL.Minutes())
	if mins < 1 {
		mins = 1
	}

	textBody := fmt.Sprintf(
		"Your C3 sign-in code is: %s\n\nOr complete sign-in with your one-time magic link (POST token to /api/v1/auth/passwordless/verify):\n%s\n\nThis code expires in %d minutes and can only be used once.",
		otpCode, magicLink, mins,
	)
	htmlBody := fmt.Sprintf(
		"<p>Your C3 sign-in code is: <strong>%s</strong></p><p>Or open your one-time sign-in link: <a href=\"%s\">Sign in to C3</a></p><p>Expires in %d minutes.</p>",
		otpCode, magicLink, mins,
	)

	if err := s.mail.Send(ctx, mailer.Message{
		To:       email,
		Subject:  fmt.Sprintf("Your C3 sign-in code: %s", otpCode),
		TextBody: textBody,
		HTMLBody: htmlBody,
	}); err != nil {
		return fmt.Errorf("dispatch passwordless email: %w", err)
	}

	s.log.Info("passwordless challenge issued",
		zap.String("challenge_id", ch.ID.String()),
		zap.String("email", email),
	)
	return nil
}

// VerifyPasswordlessOTP validates a 6-digit OTP bound to rawEmail, enforces attempt
// limits and expiry, atomically consumes the challenge, upserts the verified user,
// and mints a fresh TokenPair (access JWT + refresh token family).
func (s *Service) VerifyPasswordlessOTP(ctx context.Context, rawEmail, rawCode string) (TokenPair, error) {
	email, err := normalizeEmail(rawEmail)
	if err != nil {
		return TokenPair{}, err
	}
	code := strings.TrimSpace(rawCode)
	if len(code) != 6 {
		return TokenPair{}, ErrInvalidOTPCode
	}

	ch, err := s.repo.GetLatestActiveChallengeByEmail(ctx, email)
	if err != nil {
		return TokenPair{}, ErrInvalidOTPCode
	}

	now := s.now()
	if !ch.ExpiresAt.After(now) {
		return TokenPair{}, ErrInvalidOTPCode
	}
	if ch.Attempts >= ch.MaxAttempts {
		return TokenPair{}, ErrTooManyAttempts
	}

	expected := hashOTP(email, code)
	if subtle.ConstantTimeCompare([]byte(ch.OTPHash), []byte(expected)) != 1 {
		attempts, maxAttempts, incErr := s.repo.IncrementChallengeAttempts(ctx, ch.ID)
		if incErr == nil && attempts >= maxAttempts {
			return TokenPair{}, ErrTooManyAttempts
		}
		return TokenPair{}, ErrInvalidOTPCode
	}

	consumed, err := s.repo.ConsumeAuthChallenge(ctx, ch.ID, now)
	if err != nil {
		return TokenPair{}, err
	}
	if !consumed {
		return TokenPair{}, ErrInvalidOTPCode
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
		return TokenPair{}, ErrInvalidMagicToken
	}
	return s.completeEmailLogin(ctx, ch.Email, "", now)
}

// StartOIDC generates single-use CSRF state, OIDC nonce, and RFC 7636 PKCE S256
// verifier, persists them server-side, and returns the provider's authorization URL.
func (s *Service) StartOIDC(ctx context.Context, providerName, redirectTo string) (string, error) {
	provider, err := s.getProvider(providerName)
	if err != nil {
		return "", err
	}
	if err := s.validateRedirectTarget(redirectTo); err != nil {
		return "", err
	}

	state, err := generateRandomToken(32)
	if err != nil {
		return "", fmt.Errorf("generate oidc state: %w", err)
	}
	nonce, err := generateRandomToken(24)
	if err != nil {
		return "", fmt.Errorf("generate oidc nonce: %w", err)
	}
	// RFC 7636 §4.1: PKCE code_verifier is 43–128 URL-safe characters (32 random bytes -> 43 base64url chars).
	pkceVerifier, err := generateRandomToken(32)
	if err != nil {
		return "", fmt.Errorf("generate pkce verifier: %w", err)
	}

	now := s.now()
	if err := s.repo.SaveOIDCState(ctx, OIDCState{
		StateHash:    sha256Hex(state),
		Provider:     provider.Info().Name,
		Nonce:        nonce,
		PKCEVerifier: pkceVerifier,
		RedirectTo:   strings.TrimSpace(redirectTo),
		ExpiresAt:    now.Add(s.cfg.OIDCStateTTL),
		CreatedAt:    now,
	}); err != nil {
		return "", err
	}

	return provider.AuthCodeURL(state, nonce, pkceVerifier), nil
}

// CompleteOIDC atomically consumes the server-side state (CSRF + replay protection),
// exchanges the authorization code with PKCE verifier, verifies the signed OIDC ID Token
// and nonce, links or creates the user account, and issues a TokenPair.
func (s *Service) CompleteOIDC(ctx context.Context, providerName, rawState, code string) (TokenPair, string, error) {
	provider, err := s.getProvider(providerName)
	if err != nil {
		return TokenPair{}, "", err
	}
	state := strings.TrimSpace(rawState)
	code = strings.TrimSpace(code)
	if state == "" || code == "" {
		return TokenPair{}, "", ErrInvalidOIDCState
	}

	now := s.now()
	savedState, err := s.repo.ConsumeOIDCState(ctx, sha256Hex(state), provider.Info().Name, now)
	if err != nil {
		return TokenPair{}, "", ErrInvalidOIDCState
	}

	claims, err := provider.ExchangeAndVerify(ctx, code, savedState.PKCEVerifier, savedState.Nonce)
	if err != nil {
		s.log.Warn("oidc exchange failed",
			zap.String("provider", provider.Info().Name),
			zap.Error(err),
		)
		return TokenPair{}, "", ErrOIDCExchangeFailed
	}

	if strings.TrimSpace(claims.Subject) == "" {
		return TokenPair{}, "", ErrOIDCExchangeFailed
	}

	email, err := normalizeEmail(claims.Email)
	if err != nil {
		return TokenPair{}, "", ErrInvalidEmail
	}
	// Security invariant: never auto-link or trust an unverified OIDC email (prevents account takeover).
	if !claims.EmailVerified {
		return TokenPair{}, "", ErrUnverifiedOIDCEmail
	}

	// 1. Prefer existing (provider, sub) link if this OIDC identity has signed in before.
	user, err := s.repo.GetUserByOIDCIdentity(ctx, provider.Info().Name, claims.Subject)
	if err != nil {
		if !errors.Is(err, ErrUserNotFound) {
			return TokenPair{}, "", err
		}
		// 2. Otherwise upsert by verified email so Google + Passwordless share ONE account.
		verifiedAt := now
		user, err = s.repo.UpsertUserByEmail(ctx, User{
			ID:              uuid.New(),
			Email:           email,
			DisplayName:     strings.TrimSpace(claims.DisplayName),
			Role:            "member",
			EmailVerifiedAt: &verifiedAt,
			CreatedAt:       now,
			UpdatedAt:       now,
		})
		if err != nil {
			return TokenPair{}, "", err
		}
	}

	if _, err := s.repo.LinkUserIdentity(ctx, UserIdentity{
		ID:              uuid.New(),
		UserID:          user.ID,
		Provider:        provider.Info().Name,
		ProviderSubject: claims.Subject,
		Email:           email,
		CreatedAt:       now,
	}); err != nil {
		return TokenPair{}, "", err
	}

	pair, err := s.mintTokenPair(ctx, user, uuid.New(), now)
	if err != nil {
		return TokenPair{}, "", err
	}

	s.log.Info("oidc login succeeded",
		zap.String("provider", provider.Info().Name),
		zap.String("user_id", user.ID.String()),
	)
	return pair, savedState.RedirectTo, nil
}

// Refresh rotates a valid single-use refresh token inside one atomic transaction.
// Replaying an already-rotated or revoked token revokes the entire session family
// (RFC 9700) and returns ErrRefreshTokenReused.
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
	verifiedAt := now
	user, err := s.repo.UpsertUserByEmail(ctx, User{
		ID:              uuid.New(),
		Email:           email,
		DisplayName:     displayName,
		Role:            "member",
		EmailVerifiedAt: &verifiedAt,
		CreatedAt:       now,
		UpdatedAt:       now,
	})
	if err != nil {
		return TokenPair{}, err
	}
	return s.mintTokenPair(ctx, user, uuid.New(), now)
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
	parsed, err := url.Parse(target)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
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

func normalizeEmail(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > 254 {
		return "", ErrInvalidEmail
	}
	addr, err := mail.ParseAddress(trimmed)
	if err != nil || addr.Address == "" || !strings.Contains(addr.Address, "@") {
		return "", ErrInvalidEmail
	}
	// Reject display-name syntax like "Alice <alice@example.com>" — expect plain email.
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

func hashOTP(email, code string) string {
	return sha256Hex(email + "\n" + code)
}

func sha256Hex(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}
