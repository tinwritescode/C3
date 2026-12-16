package identity_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/tinwritescode/C3/internal/config"
	"github.com/tinwritescode/C3/internal/identity"
	"github.com/tinwritescode/C3/internal/platform/auth"
	"github.com/tinwritescode/C3/internal/platform/httpserver"
)

func TestIdentityHTTPFlowsAndOpenAPISpec(t *testing.T) {
	cfg := config.Config{
		AppEnv:           "development",
		BodyLimit:        "1M",
		CORSAllowOrigins: []string{"*"},
		RequestTimeout:   5 * time.Second,
		JWTSecret:        "identity-http-test-secret-32-bytes!",
		JWTIssuer:        "c3-test",
		JWTTTL:           15 * time.Minute,
	}
	tm, err := auth.NewTokenManager(cfg.JWTSecret, cfg.JWTIssuer, cfg.JWTTTL)
	require.NoError(t, err)

	googleStub := &stubOIDCProvider{
		info: identity.ProviderInfo{
			Name:        "google",
			DisplayName: "Google",
			Issuer:      identity.GoogleIssuerURL,
		},
		claims: identity.OIDCClaims{
			Subject:       "google-sub-http-1",
			Email:         "carol@example.com",
			EmailVerified: true,
			DisplayName:   "Carol Le",
		},
	}
	mail := &spyMailer{}
	svc := identity.NewService(
		identity.NewMemoryRepository(),
		tm,
		mail,
		[]identity.OIDCProvider{googleStub},
		identity.ServiceConfig{PublicBaseURL: "https://c3-api.example.com"},
		zap.NewNop(),
	)

	srv := httpserver.New(cfg, zap.NewNop())
	protectedAPI := auth.RequireBearerAuth(srv.API(), tm)
	h := identity.NewHandler(svc, zap.NewNop())
	h.RegisterPublicRoutes(srv.API())
	h.RegisterProtectedRoutes(protectedAPI)

	// 0. OpenAPI 3.1 documents all Passwordless, OIDC, Refresh, Logout, and Profile endpoints.
	specRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(specRec, httptest.NewRequest(http.MethodGet, "/openapi.json", nil))
	require.Equal(t, http.StatusOK, specRec.Code)
	var spec map[string]any
	require.NoError(t, json.Unmarshal(specRec.Body.Bytes(), &spec))
	paths := spec["paths"].(map[string]any)
	for _, p := range []string{
		"/api/v1/auth/passwordless/start",
		"/api/v1/auth/passwordless/verify",
		"/api/v1/auth/oidc/providers",
		"/api/v1/auth/oidc/{provider}/start",
		"/api/v1/auth/oidc/{provider}/callback",
		"/api/v1/auth/refresh",
		"/api/v1/auth/logout",
		"/api/v1/auth/profile",
	} {
		assert.Contains(t, paths, p)
	}

	// 1. GET /api/v1/auth/oidc/providers lists Google.
	provRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(provRec, httptest.NewRequest(http.MethodGet, "/api/v1/auth/oidc/providers", nil))
	require.Equal(t, http.StatusOK, provRec.Code)
	assert.Contains(t, provRec.Body.String(), `"google"`)

	// 2. GET /api/v1/auth/oidc/google/start redirects (302) by default; ?redirect=false returns 200 JSON.
	start302Rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(start302Rec, httptest.NewRequest(http.MethodGet, "/api/v1/auth/oidc/google/start", nil))
	require.Equal(t, http.StatusFound, start302Rec.Code)
	assert.Contains(t, start302Rec.Header().Get("Location"), "accounts.google.com")

	startJSONRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(startJSONRec, httptest.NewRequest(http.MethodGet, "/api/v1/auth/oidc/google/start?redirect=false", nil))
	require.Equal(t, http.StatusOK, startJSONRec.Code)
	assert.Contains(t, startJSONRec.Body.String(), "authorization_url")

	// 3. GET /api/v1/auth/oidc/google/callback returns TokenPair.
	cbReq := httptest.NewRequest(http.MethodGet, "/api/v1/auth/oidc/google/callback?state="+googleStub.lastState+"&code=ok-code", nil)
	cbRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(cbRec, cbReq)
	require.Equal(t, http.StatusOK, cbRec.Code)

	var oidcPair identity.TokenPair
	require.NoError(t, json.Unmarshal(cbRec.Body.Bytes(), &oidcPair))
	assert.Equal(t, "carol@example.com", oidcPair.User.Email)
	assert.NotEmpty(t, oidcPair.AccessToken)
	assert.NotEmpty(t, oidcPair.RefreshToken)

	// 4. GET /api/v1/auth/profile with issued Bearer JWT returns User + Google identity.
	profReq := httptest.NewRequest(http.MethodGet, "/api/v1/auth/profile", nil)
	profReq.Header.Set(echo.HeaderAuthorization, "Bearer "+oidcPair.AccessToken)
	profRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(profRec, profReq)
	require.Equal(t, http.StatusOK, profRec.Code)

	var prof identity.UserProfile
	require.NoError(t, json.Unmarshal(profRec.Body.Bytes(), &prof))
	assert.Equal(t, oidcPair.User.ID, prof.User.ID)
	require.Len(t, prof.Identities, 1)
	assert.Equal(t, "google", prof.Identities[0].Provider)

	// 5. POST /api/v1/auth/passwordless/start -> 202 Accepted; POST /verify with OTP -> 200 TokenPair.
	pwStartReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/passwordless/start",
		bytes.NewBufferString(`{"email":"carol@example.com"}`))
	pwStartReq.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	pwStartRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(pwStartRec, pwStartReq)
	require.Equal(t, http.StatusAccepted, pwStartRec.Code)

	otp := otpRegex.FindStringSubmatch(mail.last().TextBody)[1]
	pwVerifyReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/passwordless/verify",
		bytes.NewBufferString(`{"email":"carol@example.com","code":"`+otp+`"}`))
	pwVerifyReq.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	pwVerifyRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(pwVerifyRec, pwVerifyReq)
	require.Equal(t, http.StatusOK, pwVerifyRec.Code)

	var pwPair identity.TokenPair
	require.NoError(t, json.Unmarshal(pwVerifyRec.Body.Bytes(), &pwPair))
	assert.Equal(t, oidcPair.User.ID, pwPair.User.ID)

	// 6. POST /api/v1/auth/refresh rotates token; replaying old token -> 401.
	refReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/refresh",
		bytes.NewBufferString(`{"refresh_token":"`+pwPair.RefreshToken+`"}`))
	refReq.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	refRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(refRec, refReq)
	require.Equal(t, http.StatusOK, refRec.Code)

	var rotated identity.TokenPair
	require.NoError(t, json.Unmarshal(refRec.Body.Bytes(), &rotated))
	assert.NotEqual(t, pwPair.RefreshToken, rotated.RefreshToken)

	reuseReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/refresh",
		bytes.NewBufferString(`{"refresh_token":"`+pwPair.RefreshToken+`"}`))
	reuseReq.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	reuseRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(reuseRec, reuseReq)
	require.Equal(t, http.StatusUnauthorized, reuseRec.Code)

	// 7. POST /api/v1/auth/logout -> 204 No Content.
	logoutReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/logout",
		bytes.NewBufferString(`{"refresh_token":"`+oidcPair.RefreshToken+`"}`))
	logoutReq.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	logoutRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(logoutRec, logoutReq)
	require.Equal(t, http.StatusNoContent, logoutRec.Code)
}
