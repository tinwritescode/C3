// Package auth provides Bearer JWT authentication built on github.com/labstack/echo-jwt/v4
// with pluggable verifiers (Clerk via github.com/clerk/clerk-sdk-go/v2 or local HS256 via
// github.com/golang-jwt/jwt/v5), paired with OpenAPI 3.1 BearerAuth integration for Huma v2
// and Scalar UI.
package auth

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

// BearerSchemeName is the OpenAPI 3.1 security scheme key registered in
// components.securitySchemes and referenced by protected operations (DRY).
const BearerSchemeName = "bearerAuth"

// DefaultRole is assigned when a verified token carries no explicit role claim.
const DefaultRole = "member"

// Principal represents the authenticated caller extracted from a verified JWT.
// Handlers read it from standard context.Context without importing echo, jwt, or Clerk SDKs.
type Principal struct {
	UserID string `json:"user_id" example:"user_2abc123" doc:"Authenticated subject identifier"`
	Role   string `json:"role" example:"member" doc:"Assigned authorization role"`
}

// Verifier validates a raw Bearer JWT and returns the authenticated Principal.
// Both ClerkVerifier (production) and TokenManager (local dev/tests) implement this seam.
type Verifier interface {
	Verify(ctx context.Context, rawToken string) (Principal, error)
}

type principalContextKey struct{}

// ContextWithPrincipal returns a child context carrying the authenticated Principal.
func ContextWithPrincipal(ctx context.Context, p Principal) context.Context {
	return context.WithValue(ctx, principalContextKey{}, p)
}

// PrincipalFromContext extracts the authenticated Principal from ctx, if present.
func PrincipalFromContext(ctx context.Context) (Principal, bool) {
	p, ok := ctx.Value(principalContextKey{}).(Principal)
	return p, ok
}

// Claims defines the JWT payload signed and verified by TokenManager.
type Claims struct {
	Role string `json:"role"`
	jwt.RegisteredClaims
}

// TokenManager issues and validates HS256 JWT bearer tokens using golang-jwt/jwt/v5.
type TokenManager struct {
	secret []byte
	issuer string
	ttl    time.Duration
	now    func() time.Time
}

// NewTokenManager constructs a validated TokenManager.
func NewTokenManager(secret, issuer string, ttl time.Duration) (*TokenManager, error) {
	if secret == "" {
		return nil, errors.New("jwt secret must not be empty")
	}
	if ttl <= 0 {
		return nil, errors.New("jwt ttl must be positive")
	}
	if issuer == "" {
		issuer = "c3-api"
	}
	return &TokenManager{
		secret: []byte(secret),
		issuer: issuer,
		ttl:    ttl,
		now:    func() time.Time { return time.Now().UTC() },
	}, nil
}

// Issue creates a signed HS256 JWT for the given subject and role.
func (m *TokenManager) Issue(userID, role string) (string, int64, error) {
	if userID == "" {
		return "", 0, errors.New("user id must not be empty")
	}
	if role == "" {
		role = DefaultRole
	}

	now := m.now()
	claims := Claims{
		Role: role,
		RegisteredClaims: jwt.RegisteredClaims{
			ID:        uuid.NewString(),
			Issuer:    m.issuer,
			Subject:   userID,
			IssuedAt:  jwt.NewNumericDate(now),
			NotBefore: jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(m.ttl)),
		},
	}

	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	signed, err := token.SignedString(m.secret)
	if err != nil {
		return "", 0, fmt.Errorf("sign jwt: %w", err)
	}
	return signed, int64(m.ttl.Seconds()), nil
}

// Parse verifies the token's HS256 signature, issuer, and standard time claims.
func (m *TokenManager) Parse(rawToken string) (*Claims, error) {
	claims := &Claims{}
	parsed, err := jwt.ParseWithClaims(
		rawToken,
		claims,
		func(_ *jwt.Token) (any, error) {
			return m.secret, nil
		},
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
		jwt.WithIssuer(m.issuer),
		jwt.WithExpirationRequired(),
		jwt.WithTimeFunc(m.now),
	)
	if err != nil {
		return nil, fmt.Errorf("parse jwt: %w", err)
	}
	if !parsed.Valid || claims.Subject == "" {
		return nil, errors.New("invalid jwt claims")
	}
	return claims, nil
}

// Verify implements Verifier for local HS256 JWT tokens.
func (m *TokenManager) Verify(_ context.Context, rawToken string) (Principal, error) {
	claims, err := m.Parse(rawToken)
	if err != nil {
		return Principal{}, err
	}
	role := claims.Role
	if role == "" {
		role = DefaultRole
	}
	return Principal{
		UserID: claims.Subject,
		Role:   role,
	}, nil
}
