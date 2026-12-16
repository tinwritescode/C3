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
	"strings"
	"sync"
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
		"sid": "sess_2orgAdmin",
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

	// 2. Second valid Clerk session JWT (personal account, no org) reuses cached JWKS -> default role.
	personalToken := signClerkJWT(t, priv, "test-clerk-kid-1", jwt.MapClaims{
		"iss": "https://demo.clerk.accounts.dev",
		"sub": "user_2clerkMember",
		"sid": "sess_2member",
		"azp": "https://app.tinwritescode.xyz",
		"iat": now.Add(-time.Minute).Unix(),
		"nbf": now.Add(-time.Minute).Unix(),
		"exp": now.Add(5 * time.Minute).Unix(),
	})
	p2, err := verifier.Verify(context.Background(), personalToken)
	require.NoError(t, err)
	assert.Equal(t, "user_2clerkMember", p2.UserID)
	assert.Equal(t, auth.DefaultRole, p2.Role)
	assert.Equal(t, int32(1), jwksHits.Load(), "Clerk SDK should reuse cached JWKS without re-fetching")

	// 3. Reject non-session JWT (missing sid) and JWT missing exp.
	noSIDToken := signClerkJWT(t, priv, "test-clerk-kid-1", jwt.MapClaims{
		"iss": "https://demo.clerk.accounts.dev",
		"sub": "user_2customTemplate",
		"azp": "https://app.tinwritescode.xyz",
		"iat": now.Add(-time.Minute).Unix(),
		"exp": now.Add(5 * time.Minute).Unix(),
	})
	_, err = verifier.Verify(context.Background(), noSIDToken)
	require.Error(t, err)

	noExpToken := signClerkJWT(t, priv, "test-clerk-kid-1", jwt.MapClaims{
		"iss": "https://demo.clerk.accounts.dev",
		"sub": "user_2noExp",
		"sid": "sess_2noExp",
		"azp": "https://app.tinwritescode.xyz",
		"iat": now.Add(-time.Minute).Unix(),
	})
	_, err = verifier.Verify(context.Background(), noExpToken)
	require.Error(t, err)

	// 4. Reject expired token.
	expiredToken := signClerkJWT(t, priv, "test-clerk-kid-1", jwt.MapClaims{
		"iss": "https://demo.clerk.accounts.dev",
		"sub": "user_2expired",
		"sid": "sess_2expired",
		"azp": "https://app.tinwritescode.xyz",
		"iat": now.Add(-10 * time.Minute).Unix(),
		"exp": now.Add(-time.Minute).Unix(),
	})
	_, err = verifier.Verify(context.Background(), expiredToken)
	require.Error(t, err)

	// 5. Reject token signed by a different RSA key.
	tamperedToken := signClerkJWT(t, otherPriv, "test-clerk-kid-1", jwt.MapClaims{
		"iss": "https://demo.clerk.accounts.dev",
		"sub": "user_2attacker",
		"sid": "sess_2attacker",
		"azp": "https://app.tinwritescode.xyz",
		"iat": now.Add(-time.Minute).Unix(),
		"exp": now.Add(5 * time.Minute).Unix(),
	})
	_, err = verifier.Verify(context.Background(), tamperedToken)
	require.Error(t, err)

	// 6. Reject token with disallowed or missing azp when AuthorizedParties is configured.
	badAZPToken := signClerkJWT(t, priv, "test-clerk-kid-1", jwt.MapClaims{
		"iss": "https://demo.clerk.accounts.dev",
		"sub": "user_2wrongOrigin",
		"sid": "sess_2wrongOrigin",
		"azp": "https://evil.example.com",
		"iat": now.Add(-time.Minute).Unix(),
		"exp": now.Add(5 * time.Minute).Unix(),
	})
	_, err = verifier.Verify(context.Background(), badAZPToken)
	require.Error(t, err)

	missingAZPToken := signClerkJWT(t, priv, "test-clerk-kid-1", jwt.MapClaims{
		"iss": "https://demo.clerk.accounts.dev",
		"sub": "user_2missingAZP",
		"sid": "sess_2missingAZP",
		"iat": now.Add(-time.Minute).Unix(),
		"exp": now.Add(5 * time.Minute).Unix(),
	})
	_, err = verifier.Verify(context.Background(), missingAZPToken)
	require.Error(t, err)

	// 7. Reject non-Clerk issuer.
	badIssuerToken := signClerkJWT(t, priv, "test-clerk-kid-1", jwt.MapClaims{
		"iss": "https://evil.example.com",
		"sub": "user_2badIssuer",
		"sid": "sess_2badIssuer",
		"azp": "https://app.tinwritescode.xyz",
		"iat": now.Add(-time.Minute).Unix(),
		"exp": now.Add(5 * time.Minute).Unix(),
	})
	_, err = verifier.Verify(context.Background(), badIssuerToken)
	require.Error(t, err)

	// 8. Unknown kid spray is throttled locally and cannot amplify requests to Clerk /jwks.
	for i := range 6 {
		unknownKIDToken := signClerkJWT(t, priv, "unknown-kid-"+string(rune('a'+i)), jwt.MapClaims{
			"iss": "https://demo.clerk.accounts.dev",
			"sub": "user_2spray",
			"sid": "sess_2spray",
			"azp": "https://app.tinwritescode.xyz",
			"iat": now.Add(-time.Minute).Unix(),
			"exp": now.Add(5 * time.Minute).Unix(),
		})
		_, err = verifier.Verify(context.Background(), unknownKIDToken)
		require.Error(t, err)
	}
	assert.LessOrEqual(t, jwksHits.Load(), int32(2), "JWKS refresh limiter must cap unknown-kid amplification")

	// 9. Networkless verification using static CLERK_JWT_KEY (including escaped \n from single-line env vars).
	escapedPEM := strings.ReplaceAll(strings.TrimSpace(pubPEM), "\n", `\n`)
	staticVerifier, err := auth.NewClerkVerifier(auth.ClerkConfig{
		JWTKey: escapedPEM,
	})
	require.NoError(t, err)
	p3, err := staticVerifier.Verify(context.Background(), personalToken)
	require.NoError(t, err)
	assert.Equal(t, "user_2clerkMember", p3.UserID)

	// 10. Reject empty config, invalid PEM key, or blank-only AuthorizedParties at startup.
	_, err = auth.NewClerkVerifier(auth.ClerkConfig{})
	require.Error(t, err)
	_, err = auth.NewClerkVerifier(auth.ClerkConfig{JWTKey: "not-a-valid-pem"})
	require.Error(t, err)
	_, err = auth.NewClerkVerifier(auth.ClerkConfig{JWTKey: pubPEM, AuthorizedParties: []string{" ", ""}})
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

	now := time.Now().UTC()
	token := signClerkJWT(t, priv, "test-clerk-kid-1", jwt.MapClaims{
		"iss": "https://demo.clerk.accounts.dev",
		"sub": "user_2httpFlow",
		"sid": "sess_2httpFlow",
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
	assert.Equal(t, auth.DefaultRole, principal.Role)
}

func TestClerkVerifierCoalescesConcurrentColdStartJWKSFetch(t *testing.T) {
	priv, _, jwksJSON := generateTestRSAKey(t)

	var jwksHits atomic.Int32
	jwksServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		jwksHits.Add(1)
		time.Sleep(30 * time.Millisecond)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(jwksJSON)
	}))
	defer jwksServer.Close()

	// Use a unique secret key so Clerk SDK's package-level JWKS cache starts completely cold.
	verifier, err := auth.NewClerkVerifier(auth.ClerkConfig{
		SecretKey:  "sk_test_c3_cold_start_coalesce_" + t.Name(),
		BackendURL: jwksServer.URL,
		HTTPClient: jwksServer.Client(),
	})
	require.NoError(t, err)

	now := time.Now().UTC()
	token := signClerkJWT(t, priv, "test-clerk-kid-1", jwt.MapClaims{
		"iss": "https://demo.clerk.accounts.dev",
		"sub": "user_2concurrent",
		"sid": "sess_2concurrent",
		"iat": now.Add(-time.Minute).Unix(),
		"exp": now.Add(5 * time.Minute).Unix(),
	})

	const workers = 10
	errs := make(chan error, workers)
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			p, verifyErr := verifier.Verify(context.Background(), token)
			if verifyErr != nil {
				errs <- verifyErr
				return
			}
			if p.UserID != "user_2concurrent" {
				errs <- assert.AnError
			}
		}()
	}
	wg.Wait()
	close(errs)

	for err := range errs {
		require.NoError(t, err)
	}
	assert.Equal(t, int32(1), jwksHits.Load(), "concurrent cold-start verifications must coalesce into one /jwks fetch")
}
