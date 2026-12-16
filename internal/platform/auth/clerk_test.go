package auth_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/tinwritescode/C3/internal/config"
	"github.com/tinwritescode/C3/internal/platform/auth"
	"github.com/tinwritescode/C3/internal/platform/httpserver"
)

func generateTestRSAKey(t *testing.T) (*rsa.PrivateKey, string, []byte) {
	t.Helper()

	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)

	pubDER, err := x509.MarshalPKIXPublicKey(&priv.PublicKey)
	require.NoError(t, err)
	pubPEM := string(pem.EncodeToMemory(&pem.Block{
		Type:  "PUBLIC KEY",
		Bytes: pubDER,
	}))

	jwksPayload, err := json.Marshal(map[string]any{
		"keys": []map[string]any{
			{
				"kty": "RSA",
				"use": "sig",
				"alg": "RS256",
				"kid": "test-clerk-kid-1",
				"n":   base64.RawURLEncoding.EncodeToString(priv.N.Bytes()),
				"e":   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(priv.E)).Bytes()),
			},
		},
	})
	require.NoError(t, err)

	return priv, pubPEM, jwksPayload
}

func signClerkJWT(t *testing.T, priv *rsa.PrivateKey, kid string, claims jwt.MapClaims) string {
	t.Helper()
	tok := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	tok.Header["kid"] = kid
	signed, err := tok.SignedString(priv)
	require.NoError(t, err)
	return signed
}

func TestClerkVerifierJWKSAndSecurityChecks(t *testing.T) {
	priv, pubPEM, jwksJSON := generateTestRSAKey(t)
	otherPriv, _, _ := generateTestRSAKey(t)

	var jwksHits atomic.Int32
	jwksServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/jwks", r.URL.Path)
		assert.Equal(t, "Bearer sk_test_c3_verifier", r.Header.Get("Authorization"))
		jwksHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(jwksJSON)
	}))
	defer jwksServer.Close()

	verifier, err := auth.NewClerkVerifier(auth.ClerkConfig{
		SecretKey:         "sk_test_c3_verifier",
		AuthorizedParties: []string{"https://app.tinwritescode.xyz"},
		BackendURL:        jwksServer.URL,
		HTTPClient:        jwksServer.Client(),
	})
	require.NoError(t, err)

	now := time.Now().UTC()

	// 1. Valid Clerk v2 session JWT with active org role.
	orgToken := signClerkJWT(t, priv, "test-clerk-kid-1", jwt.MapClaims{
		"iss": "https://demo.clerk.accounts.dev",
		"sub": "user_2clerkOrgAdmin",
		"azp": "https://app.tinwritescode.xyz",
		"v":   2,
		"o": map[string]any{
			"id":  "org_123",
			"slg": "acme",
			"rol": "admin",
		},
		"iat": now.Add(-time.Minute).Unix(),
		"nbf": now.Add(-time.Minute).Unix(),
		"exp": now.Add(5 * time.Minute).Unix(),
	})
	p1, err := verifier.Verify(context.Background(), orgToken)
	require.NoError(t, err)
	assert.Equal(t, "user_2clerkOrgAdmin", p1.UserID)
	assert.Equal(t, "org:admin", p1.Role)
	assert.Equal(t, int32(1), jwksHits.Load())

	// 2. Second valid Clerk JWT (personal account, no org) reuses cached JWKS -> default "member" role.
	personalToken := signClerkJWT(t, priv, "test-clerk-kid-1", jwt.MapClaims{
		"iss": "https://demo.clerk.accounts.dev",
		"sub": "user_2clerkMember",
		"azp": "https://app.tinwritescode.xyz",
		"iat": now.Add(-time.Minute).Unix(),
		"nbf": now.Add(-time.Minute).Unix(),
		"exp": now.Add(5 * time.Minute).Unix(),
	})
	p2, err := verifier.Verify(context.Background(), personalToken)
	require.NoError(t, err)
	assert.Equal(t, "user_2clerkMember", p2.UserID)
	assert.Equal(t, "member", p2.Role)
	assert.Equal(t, int32(1), jwksHits.Load(), "Clerk SDK should reuse cached JWKS without re-fetching")

	// 3. Reject expired token.
	expiredToken := signClerkJWT(t, priv, "test-clerk-kid-1", jwt.MapClaims{
		"iss": "https://demo.clerk.accounts.dev",
		"sub": "user_2expired",
		"azp": "https://app.tinwritescode.xyz",
		"iat": now.Add(-10 * time.Minute).Unix(),
		"exp": now.Add(-time.Minute).Unix(),
	})
	_, err = verifier.Verify(context.Background(), expiredToken)
	require.Error(t, err)

	// 4. Reject token signed by a different RSA key.
	tamperedToken := signClerkJWT(t, otherPriv, "test-clerk-kid-1", jwt.MapClaims{
		"iss": "https://demo.clerk.accounts.dev",
		"sub": "user_2attacker",
		"azp": "https://app.tinwritescode.xyz",
		"iat": now.Add(-time.Minute).Unix(),
		"exp": now.Add(5 * time.Minute).Unix(),
	})
	_, err = verifier.Verify(context.Background(), tamperedToken)
	require.Error(t, err)

	// 5. Reject token with disallowed or missing azp when AuthorizedParties is configured.
	badAZPToken := signClerkJWT(t, priv, "test-clerk-kid-1", jwt.MapClaims{
		"iss": "https://demo.clerk.accounts.dev",
		"sub": "user_2wrongOrigin",
		"azp": "https://evil.example.com",
		"iat": now.Add(-time.Minute).Unix(),
		"exp": now.Add(5 * time.Minute).Unix(),
	})
	_, err = verifier.Verify(context.Background(), badAZPToken)
	require.Error(t, err)

	missingAZPToken := signClerkJWT(t, priv, "test-clerk-kid-1", jwt.MapClaims{
		"iss": "https://demo.clerk.accounts.dev",
		"sub": "user_2missingAZP",
		"iat": now.Add(-time.Minute).Unix(),
		"exp": now.Add(5 * time.Minute).Unix(),
	})
	_, err = verifier.Verify(context.Background(), missingAZPToken)
	require.Error(t, err)

	// 6. Reject non-Clerk issuer.
	badIssuerToken := signClerkJWT(t, priv, "test-clerk-kid-1", jwt.MapClaims{
		"iss": "https://evil.example.com",
		"sub": "user_2badIssuer",
		"azp": "https://app.tinwritescode.xyz",
		"iat": now.Add(-time.Minute).Unix(),
		"exp": now.Add(5 * time.Minute).Unix(),
	})
	_, err = verifier.Verify(context.Background(), badIssuerToken)
	require.Error(t, err)

	// 7. Networkless verification using static CLERK_JWT_KEY PEM public key.
	staticVerifier, err := auth.NewClerkVerifier(auth.ClerkConfig{
		JWTKey: pubPEM,
	})
	require.NoError(t, err)
	p3, err := staticVerifier.Verify(context.Background(), personalToken)
	require.NoError(t, err)
	assert.Equal(t, "user_2clerkMember", p3.UserID)

	// 8. Reject empty config or invalid PEM key at startup.
	_, err = auth.NewClerkVerifier(auth.ClerkConfig{})
	require.Error(t, err)
	_, err = auth.NewClerkVerifier(auth.ClerkConfig{JWTKey: "not-a-valid-pem"})
	require.Error(t, err)
}

func TestClerkBearerAuthHTTPFlow(t *testing.T) {
	priv, pubPEM, _ := generateTestRSAKey(t)
	verifier, err := auth.NewClerkVerifier(auth.ClerkConfig{JWTKey: pubPEM})
	require.NoError(t, err)

	cfg := config.Config{
		AppEnv:           "development",
		AuthProvider:     config.AuthProviderClerk,
		BodyLimit:        "1M",
		CORSAllowOrigins: []string{"*"},
		RequestTimeout:   5 * time.Second,
	}
	srv := httpserver.New(cfg, zap.NewNop())
	auth.RegisterMeRoute(srv.API(), verifier)

	// Unauthenticated request -> 401 RFC 9457 Problem Details + WWW-Authenticate.
	unauthReq := httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
	unauthRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(unauthRec, unauthReq)
	require.Equal(t, http.StatusUnauthorized, unauthRec.Code)
	assert.Contains(t, unauthRec.Header().Get("WWW-Authenticate"), "Bearer")
	assert.Contains(t, unauthRec.Header().Get(echo.HeaderContentType), "application/problem+json")

	// Valid Clerk Bearer JWT -> 200 with mapped Principal.
	now := time.Now().UTC()
	token := signClerkJWT(t, priv, "test-clerk-kid-1", jwt.MapClaims{
		"iss": "https://demo.clerk.accounts.dev",
		"sub": "user_2httpFlow",
		"iat": now.Add(-time.Minute).Unix(),
		"exp": now.Add(5 * time.Minute).Unix(),
	})
	meReq := httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
	meReq.Header.Set(echo.HeaderAuthorization, "Bearer "+token)
	meRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(meRec, meReq)
	require.Equal(t, http.StatusOK, meRec.Code)

	var principal auth.Principal
	require.NoError(t, json.Unmarshal(meRec.Body.Bytes(), &principal))
	assert.Equal(t, "user_2httpFlow", principal.UserID)
	assert.Equal(t, "member", principal.Role)

	// OpenAPI spec exposes /api/v1/auth/me and does NOT expose /api/v1/auth/token in Clerk mode.
	specReq := httptest.NewRequest(http.MethodGet, "/openapi.json", nil)
	specRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(specRec, specReq)
	require.Equal(t, http.StatusOK, specRec.Code)

	var spec map[string]any
	require.NoError(t, json.Unmarshal(specRec.Body.Bytes(), &spec))
	paths := spec["paths"].(map[string]any)
	assert.Contains(t, paths, "/api/v1/auth/me")
	assert.NotContains(t, paths, "/api/v1/auth/token")
}
