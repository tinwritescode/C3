package identity_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tinwritescode/C3/internal/identity"
)

// TestCoreOSOIDCProviderEndToEndWithPKCEAndRS256 exercises real coreos/go-oidc/v3
// discovery, JWKS key fetching, RS256 ID Token signature/issuer/audience/nonce
// verification, and RFC 7636 PKCE S256 challenge verification against a local
// httptest mock OIDC provider (zero external network calls).
func TestCoreOSOIDCProviderEndToEndWithPKCEAndRS256(t *testing.T) {
	privKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	const (
		kid      = "test-rsa-key-1"
		clientID = "c3-test-client-id"
	)

	var (
		issuerURL          string
		expectedChallenge  string
		nonceToEmbedInJWT  string
		receivedVerifierOK bool
	)

	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":                                issuerURL,
			"authorization_endpoint":                issuerURL + "/authorize",
			"token_endpoint":                        issuerURL + "/token",
			"jwks_uri":                              issuerURL + "/jwks",
			"id_token_signing_alg_values_supported": []string{"RS256"},
		})
	})

	mux.HandleFunc("/jwks", func(w http.ResponseWriter, _ *http.Request) {
		nBytes := privKey.N.Bytes()
		eBytes := big.NewInt(int64(privKey.E)).Bytes()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"keys": []map[string]any{
				{
					"kty": "RSA",
					"kid": kid,
					"use": "sig",
					"alg": "RS256",
					"n":   base64.RawURLEncoding.EncodeToString(nBytes),
					"e":   base64.RawURLEncoding.EncodeToString(eBytes),
				},
			},
		})
	})

	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		require.NoError(t, r.ParseForm())
		verifier := r.FormValue("code_verifier")
		sum := sha256.Sum256([]byte(verifier))
		gotChallenge := base64.RawURLEncoding.EncodeToString(sum[:])
		if gotChallenge != expectedChallenge {
			http.Error(w, "pkce mismatch", http.StatusBadRequest)
			return
		}
		receivedVerifierOK = true

		now := time.Now().UTC()
		tok := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{
			"iss":            issuerURL,
			"sub":            "google-1084567890",
			"aud":            clientID,
			"exp":            now.Add(5 * time.Minute).Unix(),
			"iat":            now.Unix(),
			"nonce":          nonceToEmbedInJWT,
			"email":          "tin@example.com",
			"email_verified": true,
			"name":           "Tin Tran",
		})
		tok.Header["kid"] = kid
		signedIDToken, signErr := tok.SignedString(privKey)
		require.NoError(t, signErr)

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": "mock-provider-access-token",
			"token_type":   "Bearer",
			"expires_in":   3600,
			"id_token":     signedIDToken,
		})
	})

	ts := httptest.NewServer(mux)
	defer ts.Close()
	issuerURL = ts.URL

	ctx := context.Background()
	prov, err := identity.NewCoreOSOIDCProvider(ctx, identity.OIDCProviderConfig{
		Name:         "google",
		DisplayName:  "Google",
		IssuerURL:    issuerURL,
		ClientID:     clientID,
		ClientSecret: "c3-test-client-secret",
		RedirectURL:  "https://c3-api.example.com/api/v1/auth/oidc/google/callback",
		HTTPClient:   ts.Client(),
	})
	require.NoError(t, err)
	assert.Equal(t, "google", prov.Info().Name)

	// 1. Build AuthCodeURL and confirm PKCE S256 challenge + nonce are emitted.
	const (
		state        = "csrf-state-xyz"
		nonce        = "nonce-abc-123"
		codeVerifier = "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"
	)
	authURLStr := prov.AuthCodeURL(state, nonce, codeVerifier)
	parsedURL, err := url.Parse(authURLStr)
	require.NoError(t, err)
	q := parsedURL.Query()
	assert.Equal(t, state, q.Get("state"))
	assert.Equal(t, nonce, q.Get("nonce"))
	assert.Equal(t, "S256", q.Get("code_challenge_method"))
	expectedChallenge = q.Get("code_challenge")
	require.NotEmpty(t, expectedChallenge)

	// 2. Exchange with matching PKCE verifier & nonce -> verified OIDCClaims.
	nonceToEmbedInJWT = nonce
	claims, err := prov.ExchangeAndVerify(ctx, "auth-code-123", codeVerifier, nonce)
	require.NoError(t, err)
	assert.True(t, receivedVerifierOK)
	assert.Equal(t, issuerURL, claims.Issuer)
	assert.Equal(t, "google-1084567890", claims.Subject)
	assert.Equal(t, "tin@example.com", claims.Email)
	assert.True(t, claims.EmailVerified)
	assert.Equal(t, "Tin Tran", claims.DisplayName)
	assert.False(t, prov.TrustsEmailForAutoLinking(claims), "non-Google custom issuer defaults to false unless opted in")

	// 3. Mismatched nonce in ID Token is rejected!
	nonceToEmbedInJWT = "tampered-nonce"
	_, err = prov.ExchangeAndVerify(ctx, "auth-code-123", codeVerifier, nonce)
	require.ErrorIs(t, err, identity.ErrOIDCExchangeFailed)

	// 4. Empty expectedNonce fails closed.
	_, err = prov.ExchangeAndVerify(ctx, "auth-code-123", codeVerifier, "")
	require.ErrorIs(t, err, identity.ErrOIDCExchangeFailed)
}
