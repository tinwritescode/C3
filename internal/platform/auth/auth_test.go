package auth_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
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

func testAuthConfig() config.Config {
	return config.Config{
		AppEnv:           "development",
		BodyLimit:        "1M",
		CORSAllowOrigins: []string{"*"},
		RequestTimeout:   5 * time.Second,
		JWTSecret:        "test-jwt-secret-key-at-least-32-bytes!",
		JWTIssuer:        "c3-test",
		JWTTTL:           15 * time.Minute,
		AuthDemoUsername: "demo",
		AuthDemoPassword: "demo1234",
	}
}

func TestTokenManagerIssueAndParse(t *testing.T) {
	tm, err := auth.NewTokenManager("test-secret-32-bytes-minimum-key", "c3-test", 10*time.Minute)
	require.NoError(t, err)

	raw, expiresIn, err := tm.Issue("alice", "admin")
	require.NoError(t, err)
	assert.Equal(t, int64(600), expiresIn)

	claims, err := tm.Parse(raw)
	require.NoError(t, err)
	assert.Equal(t, "alice", claims.Subject)
	assert.Equal(t, "admin", claims.Role)
	assert.Equal(t, "c3-test", claims.Issuer)

	// Reject token signed with a different secret.
	other, err := auth.NewTokenManager("different-secret-32-bytes-key!!", "c3-test", 10*time.Minute)
	require.NoError(t, err)
	_, err = other.Parse(raw)
	require.Error(t, err)

	// Reject expired token.
	expiredToken := jwt.NewWithClaims(jwt.SigningMethodHS256, auth.Claims{
		Role: "member",
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    "c3-test",
			Subject:   "alice",
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(-time.Minute)),
		},
	})
	expiredRaw, err := expiredToken.SignedString([]byte("test-secret-32-bytes-minimum-key"))
	require.NoError(t, err)
	_, err = tm.Parse(expiredRaw)
	require.Error(t, err)

	// Reject token missing the exp claim (jwt.WithExpirationRequired).
	noExpToken := jwt.NewWithClaims(jwt.SigningMethodHS256, auth.Claims{
		Role: "member",
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:  "c3-test",
			Subject: "alice",
		},
	})
	noExpRaw, err := noExpToken.SignedString([]byte("test-secret-32-bytes-minimum-key"))
	require.NoError(t, err)
	_, err = tm.Parse(noExpRaw)
	require.Error(t, err)
}

func TestBearerAuthHTTPFlowAndOpenAPIScheme(t *testing.T) {
	cfg := testAuthConfig()
	srv := httpserver.New(cfg, zap.NewNop())
	tm, err := auth.NewTokenManager(cfg.JWTSecret, cfg.JWTIssuer, cfg.JWTTTL)
	require.NoError(t, err)

	auth.RegisterRoutes(srv.API(), tm, auth.DemoCredentials{
		Username: cfg.AuthDemoUsername,
		Password: cfg.AuthDemoPassword,
	}, zap.NewNop())

	// 1. OpenAPI 3.1 exposes bearerAuth security scheme and attaches it to /api/v1/auth/me.
	specReq := httptest.NewRequest(http.MethodGet, "/openapi.json", nil)
	specRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(specRec, specReq)
	require.Equal(t, http.StatusOK, specRec.Code)

	var spec map[string]any
	require.NoError(t, json.Unmarshal(specRec.Body.Bytes(), &spec))
	components := spec["components"].(map[string]any)
	schemes := components["securitySchemes"].(map[string]any)
	bearer := schemes[auth.BearerSchemeName].(map[string]any)
	assert.Equal(t, "http", bearer["type"])
	assert.Equal(t, "bearer", bearer["scheme"])
	assert.Equal(t, "JWT", bearer["bearerFormat"])

	paths := spec["paths"].(map[string]any)
	meOp := paths["/api/v1/auth/me"].(map[string]any)["get"].(map[string]any)
	assert.NotEmpty(t, meOp["security"])

	// 2. Unauthenticated call to /api/v1/auth/me -> 401 RFC 9457 Problem Details + WWW-Authenticate.
	unauthReq := httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
	unauthRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(unauthRec, unauthReq)
	require.Equal(t, http.StatusUnauthorized, unauthRec.Code)
	assert.Contains(t, unauthRec.Header().Get("WWW-Authenticate"), "Bearer")
	assert.Contains(t, unauthRec.Header().Get(echo.HeaderContentType), "application/problem+json")

	// 3. Wrong credentials -> 401.
	badLoginReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/token",
		bytes.NewBufferString(`{"username":"demo","password":"wrong"}`))
	badLoginReq.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	badLoginRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(badLoginRec, badLoginReq)
	require.Equal(t, http.StatusUnauthorized, badLoginRec.Code)

	// 4. Valid credentials -> 200 with Bearer JWT.
	loginReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/token",
		bytes.NewBufferString(`{"username":"demo","password":"demo1234"}`))
	loginReq.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	loginRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(loginRec, loginReq)
	require.Equal(t, http.StatusOK, loginRec.Code)

	var tokenResp struct {
		AccessToken string `json:"access_token"`
		TokenType   string `json:"token_type"`
		ExpiresIn   int64  `json:"expires_in"`
	}
	require.NoError(t, json.Unmarshal(loginRec.Body.Bytes(), &tokenResp))
	assert.Equal(t, "Bearer", tokenResp.TokenType)
	assert.NotEmpty(t, tokenResp.AccessToken)
	assert.Equal(t, int64(900), tokenResp.ExpiresIn)

	// 5. Authenticated call with Bearer token -> 200 with decoded Principal.
	meReq := httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
	meReq.Header.Set(echo.HeaderAuthorization, "Bearer "+tokenResp.AccessToken)
	meRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(meRec, meReq)
	require.Equal(t, http.StatusOK, meRec.Code)

	var principal auth.Principal
	require.NoError(t, json.Unmarshal(meRec.Body.Bytes(), &principal))
	assert.Equal(t, "demo", principal.UserID)
	assert.Equal(t, "member", principal.Role)
}
