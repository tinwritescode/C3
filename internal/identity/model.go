// Package identity implements the vertical feature slice for user accounts,
// Passwordless authentication (Email OTP + Magic Link), OpenID Connect (Google
// & generic OIDC Core 1.0 + OAuth 2.1 PKCE S256), and RFC 9700 Refresh Token
// rotation with family-based reuse detection.
package identity

import (
	"errors"
	"time"

	"github.com/google/uuid"
)

// Domain sentinel errors — transport-agnostic and mapped centrally in handler.go.
var (
	ErrUserNotFound                  = errors.New("user not found")
	ErrInvalidEmail                  = errors.New("valid email address is required")
	ErrInvalidOTPCode                = errors.New("verification code is invalid or expired")
	ErrInvalidMagicToken             = errors.New("magic sign-in link is invalid or expired")
	ErrTooManyAttempts               = errors.New("too many invalid verification attempts; request a new code")
	ErrResendCooldown                = errors.New("please wait before requesting another sign-in code")
	ErrProviderNotConfigured         = errors.New("requested OIDC provider is not configured")
	ErrDuplicateProvider             = errors.New("duplicate OIDC provider name")
	ErrInvalidOIDCState              = errors.New("OIDC state or browser session binding is invalid or expired")
	ErrInvalidRedirectTarget         = errors.New("redirect_to origin is not in the allowed redirect list")
	ErrUnverifiedOIDCEmail           = errors.New("OIDC provider did not verify this account's email address")
	ErrEmailLinkRequiresVerification = errors.New("an account with this email already exists; sign in with an existing method to link this provider")
	ErrOIDCExchangeFailed            = errors.New("failed to verify identity with OIDC provider")
	ErrOIDCProviderUnavailable       = errors.New("OIDC identity provider is temporarily unavailable")
	ErrOIDCAccessDenied              = errors.New("OIDC sign-in was cancelled or denied by the provider")
	ErrInvalidExchangeCode           = errors.New("OIDC exchange code is invalid or expired")
	ErrInvalidRefreshToken           = errors.New("refresh token is invalid, expired, or revoked")
	ErrRefreshTokenReused            = errors.New("refresh token reuse detected; session family revoked")
)

// User represents a persisted C3 account.
type User struct {
	ID              uuid.UUID  `json:"id" example:"550e8400-e29b-41d4-a716-446655440000" doc:"Unique user UUID"`
	Email           string     `json:"email" example:"alice@example.com" doc:"Normalized lowercase email address"`
	DisplayName     string     `json:"display_name,omitempty" example:"Alice Nguyen" doc:"Optional display name from OIDC profile"`
	Role            string     `json:"role" example:"member" doc:"Authorization role embedded into JWT claims"`
	EmailVerifiedAt *time.Time `json:"email_verified_at,omitempty" doc:"UTC timestamp when the user's email was verified"`
	CreatedAt       time.Time  `json:"created_at" doc:"UTC creation timestamp"`
	UpdatedAt       time.Time  `json:"updated_at" doc:"UTC last-updated timestamp"`
}

// UserIdentity links an external OIDC (issuer, sub) pair to a User per OIDC Core §5.7.
type UserIdentity struct {
	ID              uuid.UUID `json:"id" doc:"Unique identity link UUID"`
	UserID          uuid.UUID `json:"user_id" doc:"Owning C3 user UUID"`
	Provider        string    `json:"provider" example:"google" doc:"Configured OIDC provider name"`
	Issuer          string    `json:"issuer" example:"https://accounts.google.com" doc:"Verified OIDC issuer URL (iss claim)"`
	ProviderSubject string    `json:"provider_subject" doc:"Immutable OIDC sub claim from the provider"`
	Email           string    `json:"email" example:"alice@example.com" doc:"Email reported by the OIDC provider"`
	CreatedAt       time.Time `json:"created_at" doc:"UTC link timestamp"`
}

// UserProfile bundles a User with their linked OIDC identities.
type UserProfile struct {
	User       User           `json:"user" doc:"Authenticated user record"`
	Identities []UserIdentity `json:"identities" doc:"External OIDC identities linked to this account"`
}

// AuthChallenge stores keyed HMAC-SHA256 OTP hashes and SHA-256 Magic Link hashes (never plaintext).
type AuthChallenge struct {
	ID             uuid.UUID
	Email          string
	OTPHash        string
	MagicTokenHash string
	Attempts       int32
	MaxAttempts    int32
	ExpiresAt      time.Time
	ConsumedAt     *time.Time
	CreatedAt      time.Time
}

// OIDCState stores single-use server-side CSRF state, browser binding hash, OIDC nonce, and PKCE S256 verifier.
type OIDCState struct {
	StateHash          string
	Provider           string
	BrowserBindingHash string
	Nonce              string
	PKCEVerifier       string
	RedirectTo         string
	ExpiresAt          time.Time
	CreatedAt          time.Time
}

// OIDCExchangeCode stores a 60-second single-use handoff code bound to the initiating
// browser cookie and exchanged by SPAs via POST /api/v1/auth/oidc/exchange.
type OIDCExchangeCode struct {
	CodeHash           string
	UserID             uuid.UUID
	BrowserBindingHash string
	ExpiresAt          time.Time
	CreatedAt          time.Time
}

// RefreshToken represents a persisted hashed refresh token participating in a rotation family.
type RefreshToken struct {
	ID           uuid.UUID
	FamilyID     uuid.UUID
	UserID       uuid.UUID
	TokenHash    string
	ExpiresAt    time.Time
	RevokedAt    *time.Time
	ReplacedByID *uuid.UUID
	CreatedAt    time.Time
}

// OIDCClaims captures cryptographically verified identity claims returned by an OIDCProvider.
type OIDCClaims struct {
	Issuer        string
	Subject       string
	Email         string
	EmailVerified bool
	DisplayName   string
	HostedDomain  string // Google Workspace `hd` claim (empty for consumer Gmail/third-party)
}

// StartOIDCResult holds the authorization URL and the browser-binding cookie value for RFC 9700 CSRF defense.
type StartOIDCResult struct {
	AuthorizationURL     string
	BrowserBindingCookie string
}

// OIDCCallbackResult holds either a direct TokenPair (API callback) or a safe SPA RedirectURL carrying a 60s single-use code.
type OIDCCallbackResult struct {
	TokenPair   *TokenPair
	RedirectURL string
}

// TokenPair is returned after Passwordless verification, OIDC completion/exchange, or token refresh.
type TokenPair struct {
	AccessToken  string `json:"access_token" doc:"Short-lived HS256 JWT bearer token"`
	TokenType    string `json:"token_type" example:"Bearer" doc:"OAuth 2.0 token type"`
	ExpiresIn    int64  `json:"expires_in" example:"3600" doc:"Access token lifetime in seconds"`
	RefreshToken string `json:"refresh_token" doc:"Single-use opaque refresh token rotated on every POST /api/v1/auth/refresh"`
	User         User   `json:"user" doc:"Authenticated user record"`
}

// ProviderInfo describes a configured OIDC provider exposed to clients for rendering login buttons.
type ProviderInfo struct {
	Name        string `json:"name" example:"google" doc:"URL path identifier used in /api/v1/auth/oidc/{provider}/start"`
	DisplayName string `json:"display_name" example:"Google" doc:"Human-friendly provider label"`
	Issuer      string `json:"issuer" example:"https://accounts.google.com" doc:"OIDC Discovery issuer URL"`
}
