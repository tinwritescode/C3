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
	ErrUserNotFound          = errors.New("user not found")
	ErrInvalidEmail          = errors.New("valid email address is required")
	ErrInvalidOTPCode        = errors.New("verification code is invalid or expired")
	ErrInvalidMagicToken     = errors.New("magic sign-in link is invalid or expired")
	ErrTooManyAttempts       = errors.New("too many invalid verification attempts; request a new code")
	ErrProviderNotConfigured = errors.New("requested OIDC provider is not configured")
	ErrInvalidOIDCState      = errors.New("OIDC state is invalid or expired")
	ErrInvalidRedirectTarget = errors.New("redirect_to origin is not in the allowed redirect list")
	ErrUnverifiedOIDCEmail   = errors.New("OIDC provider did not verify this account's email address")
	ErrOIDCExchangeFailed    = errors.New("failed to verify identity with OIDC provider")
	ErrInvalidRefreshToken   = errors.New("refresh token is invalid, expired, or revoked")
	ErrRefreshTokenReused    = errors.New("refresh token reuse detected; session family revoked")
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

// UserIdentity links an external OIDC provider subject (e.g., Google sub) to a User.
type UserIdentity struct {
	ID              uuid.UUID `json:"id" doc:"Unique identity link UUID"`
	UserID          uuid.UUID `json:"user_id" doc:"Owning C3 user UUID"`
	Provider        string    `json:"provider" example:"google" doc:"OIDC provider identifier"`
	ProviderSubject string    `json:"provider_subject" doc:"Immutable OIDC sub claim from the provider"`
	Email           string    `json:"email" example:"alice@example.com" doc:"Email reported by the OIDC provider"`
	CreatedAt       time.Time `json:"created_at" doc:"UTC link timestamp"`
}

// UserProfile bundles a User with their linked OIDC identities.
type UserProfile struct {
	User       User           `json:"user" doc:"Authenticated user record"`
	Identities []UserIdentity `json:"identities" doc:"External OIDC identities linked to this account"`
}

// AuthChallenge stores hashed Passwordless OTP and Magic Link credentials (never plaintext).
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

// OIDCState stores single-use server-side CSRF state, OIDC nonce, and PKCE S256 verifier.
type OIDCState struct {
	StateHash    string
	Provider     string
	Nonce        string
	PKCEVerifier string
	RedirectTo   string
	ExpiresAt    time.Time
	CreatedAt    time.Time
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

// OIDCClaims captures verified identity claims returned by an OIDCProvider.
type OIDCClaims struct {
	Subject       string
	Email         string
	EmailVerified bool
	DisplayName   string
}

// TokenPair is returned after Passwordless verification, OIDC callback, or token refresh.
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
