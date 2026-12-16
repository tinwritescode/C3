package identity_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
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

func TestIdentityHTTPFlows(t *testing.T) {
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
		trustEmailLink: true,
		claims: identity.OIDCClaims{
			Issuer:        identity.GoogleIssuerURL,
			Subject:       "google-sub-http-1",
			Email:         "carol@gmail.com",
			EmailVerified: true,
			DisplayName:   "Carol Le",
		},
	}
	mail := &spyMailer{}
	svc, err := identity.NewService(
		identity.NewMemoryRepository(),
		tm,
		mail,
		[]identity.OIDCProvider{googleStub},
		identity.ServiceConfig{
			FrontendBaseURL:        "https://app.example.com",
			OTPSecret:              cfg.JWTSecret,
			AllowedRedirectOrigins: []string{"https://app.example.com"},
		},
		zap.NewNop(),
	)
	require.NoError(t, err)

	srv := httpserver.New(cfg, zap.NewNop())
	protectedAPI := auth.RequireBearerAuth(srv.API(), tm)
	h := identity.NewHandler(svc, false, zap.NewNop())
	h.RegisterPublicRoutes(srv.API())
	h.RegisterProtectedRoutes(protectedAPI)

	// 1. GET /api/v1/auth/oidc/providers lists Google.
	provRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(provRec, httptest.NewRequest(http.MethodGet, "/api/v1/auth/oidc/providers", nil))
	require.Equal(t, http.StatusOK, provRec.Code)
	assert.Contains(t, provRec.Body.String(), `"google"`)

	// 2. GET /api/v1/auth/oidc/google/start sets HttpOnly browser-binding cookie and 302 Location.
	start302Rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(start302Rec, httptest.NewRequest(http.MethodGet, "/api/v1/auth/oidc/google/start?redirect_to=https://app.example.com/cb", nil))
	require.Equal(t, http.StatusFound, start302Rec.Code)
	assert.Contains(t, start302Rec.Header().Get("Location"), "accounts.google.com")
	assert.Equal(t, "no-store", start302Rec.Header().Get("Cache-Control"))
	startCookies := start302Rec.Result().Cookies()
	require.Len(t, startCookies, 1)
	assert.Equal(t, "c3_oidc_bind", startCookies[0].Name)
	assert.True(t, startCookies[0].HttpOnly)

	// 2b. Callback WITHOUT browser-binding cookie is rejected (Login CSRF defense).
	csrfReq := httptest.NewRequest(http.MethodGet, "/api/v1/auth/oidc/google/callback?state="+googleStub.lastState+"&code=ok-code", nil)
	csrfRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(csrfRec, csrfReq)
	require.Equal(t, http.StatusUnauthorized, csrfRec.Code)

	// 2c. Callback WITH matching cookie redirects (302) to SPA with 60s single-use exchange code
	//     and preserves c3_oidc_bind until POST /oidc/exchange verifies & clears it.
	cbReq := httptest.NewRequest(http.MethodGet, "/api/v1/auth/oidc/google/callback?state="+googleStub.lastState+"&code=ok-code", nil)
	cbReq.AddCookie(startCookies[0])
	cbRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(cbRec, cbReq)
	require.Equal(t, http.StatusFound, cbRec.Code)
	assert.Equal(t, "no-store", cbRec.Header().Get("Cache-Control"))
	locURL, err := url.Parse(cbRec.Header().Get("Location"))
	require.NoError(t, err)
	assert.Equal(t, "app.example.com", locURL.Host)
	exchangeCode := locURL.Query().Get("code")
	require.NotEmpty(t, exchangeCode)

	exReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/oidc/exchange",
		bytes.NewBufferString(`{"code":"`+exchangeCode+`"}`))
	exReq.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	exReq.AddCookie(startCookies[0])
	exRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(exRec, exReq)
	require.Equal(t, http.StatusOK, exRec.Code)
	assert.Equal(t, "no-store", exRec.Header().Get("Cache-Control"))
	assert.Equal(t, "no-cache", exRec.Header().Get("Pragma"))

	var oidcPair identity.TokenPair
	require.NoError(t, json.Unmarshal(exRec.Body.Bytes(), &oidcPair))
	assert.Equal(t, "carol@gmail.com", oidcPair.User.Email)

	// 2d. Provider consent denial (?error=access_denied) -> clean 401 instead of 422.
	denyStartRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(denyStartRec, httptest.NewRequest(http.MethodGet, "/api/v1/auth/oidc/google/start?redirect=false", nil))
	require.Equal(t, http.StatusOK, denyStartRec.Code)
	denyReq := httptest.NewRequest(http.MethodGet, "/api/v1/auth/oidc/google/callback?state="+googleStub.lastState+"&error=access_denied", nil)
	denyReq.AddCookie(denyStartRec.Result().Cookies()[0])
	denyRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(denyRec, denyReq)
	require.Equal(t, http.StatusUnauthorized, denyRec.Code)

	// 3. GET /api/v1/auth/profile with issued Bearer JWT returns User + Google identity.
	profReq := httptest.NewRequest(http.MethodGet, "/api/v1/auth/profile", nil)
	profReq.Header.Set(echo.HeaderAuthorization, "Bearer "+oidcPair.AccessToken)
	profRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(profRec, profReq)
	require.Equal(t, http.StatusOK, profRec.Code)

	var prof identity.UserProfile
	require.NoError(t, json.Unmarshal(profRec.Body.Bytes(), &prof))
	assert.Equal(t, oidcPair.User.ID, prof.User.ID)
	require.Len(t, prof.Identities, 1)
	assert.Equal(t, identity.GoogleIssuerURL, prof.Identities[0].Issuer)

	// 4. POST /api/v1/auth/passwordless/start -> 202 Accepted; POST /verify -> 200 + Cache-Control: no-store.
	pwStartReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/passwordless/start",
		bytes.NewBufferString(`{"email":"carol@gmail.com"}`))
	pwStartReq.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	pwStartRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(pwStartRec, pwStartReq)
	require.Equal(t, http.StatusAccepted, pwStartRec.Code)

	otp := otpRegex.FindStringSubmatch(mail.last().TextBody)[1]
	pwVerifyReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/passwordless/verify",
		bytes.NewBufferString(`{"email":"carol@gmail.com","code":"`+otp+`"}`))
	pwVerifyReq.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	pwVerifyRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(pwVerifyRec, pwVerifyReq)
	require.Equal(t, http.StatusOK, pwVerifyRec.Code)
	assert.Equal(t, "no-store", pwVerifyRec.Header().Get("Cache-Control"))

	var pwPair identity.TokenPair
	require.NoError(t, json.Unmarshal(pwVerifyRec.Body.Bytes(), &pwPair))
	assert.Equal(t, oidcPair.User.ID, pwPair.User.ID)

	// 5. POST /api/v1/auth/refresh rotates token; replaying old token -> 401.
	refReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/refresh",
		bytes.NewBufferString(`{"refresh_token":"`+pwPair.RefreshToken+`"}`))
	refReq.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	refRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(refRec, refReq)
	require.Equal(t, http.StatusOK, refRec.Code)
	assert.Equal(t, "no-store", refRec.Header().Get("Cache-Control"))

	var rotated identity.TokenPair
	require.NoError(t, json.Unmarshal(refRec.Body.Bytes(), &rotated))
	assert.NotEqual(t, pwPair.RefreshToken, rotated.RefreshToken)

	reuseReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/refresh",
		bytes.NewBufferString(`{"refresh_token":"`+pwPair.RefreshToken+`"}`))
	reuseReq.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	reuseRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(reuseRec, reuseReq)
	require.Equal(t, http.StatusUnauthorized, reuseRec.Code)

	// 6. POST /api/v1/auth/logout -> 204 No Content.
	logoutReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/logout",
		bytes.NewBufferString(`{"refresh_token":"`+oidcPair.RefreshToken+`"}`))
	logoutReq.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	logoutRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(logoutRec, logoutReq)
	require.Equal(t, http.StatusNoContent, logoutRec.Code)
}
