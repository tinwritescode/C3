package httpserver_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/tinwritescode/C3/internal/config"
	"github.com/tinwritescode/C3/internal/platform/auth"
	"github.com/tinwritescode/C3/internal/platform/httpserver"
)

func testConfig() config.Config {
	return config.Config{
		AppEnv:           "development",
		Addr:             "127.0.0.1:0",
		BodyLimit:        "1M",
		CORSAllowOrigins: []string{"https://app.example.com"},
		ReadTimeout:      5 * time.Second,
		WriteTimeout:     5 * time.Second,
		IdleTimeout:      15 * time.Second,
		RequestTimeout:   5 * time.Second,
		ShutdownTimeout:  2 * time.Second,
	}
}

type sampleInput struct {
	Body struct {
		Title string `json:"title" minLength:"3" maxLength:"20" required:"true"`
	}
}

type sampleOutput struct {
	Body struct {
		Title string `json:"title"`
	}
}

func TestServerOpenAPIScalarDocsValidationAndRecover(t *testing.T) {
	srv := httpserver.New(testConfig(), zap.NewNop())

	huma.Register(srv.API(), huma.Operation{
		OperationID:   "create-sample",
		Method:        http.MethodPost,
		Path:          "/sample",
		DefaultStatus: http.StatusCreated,
	}, func(_ context.Context, input *sampleInput) (*sampleOutput, error) {
		resp := &sampleOutput{}
		resp.Body.Title = input.Body.Title
		return resp, nil
	})

	huma.Register(srv.API(), huma.Operation{
		OperationID: "boom",
		Method:      http.MethodGet,
		Path:        "/boom",
	}, func(_ context.Context, _ *struct{}) (*struct{}, error) {
		return nil, httpserver.InternalError(zap.NewNop(), errors.New("secret db connection string"))
	})

	srv.Echo().GET("/panic", func(_ echo.Context) error {
		panic("unexpected crash")
	})
	srv.Echo().GET("/echo-500", func(_ echo.Context) error {
		return echo.NewHTTPError(http.StatusInternalServerError, "raw sql secret leak")
	})

	t.Run("serves modern Scalar UI at /docs instead of Swagger UI", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/docs", nil)
		rec := httptest.NewRecorder()

		srv.Handler().ServeHTTP(rec, req)

		require.Equal(t, http.StatusOK, rec.Code)
		assert.Contains(t, rec.Header().Get(echo.HeaderContentType), "text/html")
		body := strings.ToLower(rec.Body.String())
		assert.Contains(t, body, "scalar")
		assert.NotContains(t, body, "swagger-ui")
	})

	t.Run("serves OpenAPI 3.1 JSON spec at /openapi.json", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/openapi.json", nil)
		rec := httptest.NewRecorder()

		srv.Handler().ServeHTTP(rec, req)

		require.Equal(t, http.StatusOK, rec.Code)

		var spec map[string]any
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &spec))
		assert.Equal(t, "3.1.0", spec["openapi"])
		paths, ok := spec["paths"].(map[string]any)
		require.True(t, ok)
		assert.Contains(t, paths, "/healthz")
		assert.Contains(t, paths, "/sample")
	})

	t.Run("validates input via Huma schema and returns 422 Problem Details", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/sample", bytes.NewBufferString(`{"title":"ab"}`))
		req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		rec := httptest.NewRecorder()

		srv.Handler().ServeHTTP(rec, req)

		require.Equal(t, http.StatusUnprocessableEntity, rec.Code)
		assert.NotEmpty(t, rec.Header().Get(echo.HeaderXRequestID))
		assert.Contains(t, rec.Header().Get(echo.HeaderContentType), "application/problem+json")
	})

	t.Run("masks internal 500 error details from clients", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/boom", nil)
		rec := httptest.NewRecorder()

		srv.Handler().ServeHTTP(rec, req)

		require.Equal(t, http.StatusInternalServerError, rec.Code)
		assert.NotContains(t, rec.Body.String(), "secret db connection string")
	})

	t.Run("recovers panics via Echo middleware", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/panic", nil)
		rec := httptest.NewRecorder()

		srv.Handler().ServeHTTP(rec, req)

		require.Equal(t, http.StatusInternalServerError, rec.Code)
	})

	t.Run("masks 5xx echo.HTTPError messages from clients", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/echo-500", nil)
		rec := httptest.NewRecorder()

		srv.Handler().ServeHTTP(rec, req)

		require.Equal(t, http.StatusInternalServerError, rec.Code)
		assert.NotContains(t, rec.Body.String(), "raw sql secret leak")
	})

	t.Run("handles CORS preflight using Echo middleware", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodOptions, "/healthz", nil)
		req.Header.Set("Origin", "https://app.example.com")
		rec := httptest.NewRecorder()

		srv.Handler().ServeHTTP(rec, req)

		require.Equal(t, http.StatusNoContent, rec.Code)
		assert.Equal(t, "https://app.example.com", rec.Header().Get("Access-Control-Allow-Origin"))
	})
}

func TestServerGracefulShutdown(t *testing.T) {
	srv := httpserver.New(testConfig(), zap.NewNop())

	// Bind a random free ephemeral port so parallel tests never collide.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan error, 1)
	go func() {
		done <- srv.Serve(ctx, ln)
	}()

	resp, err := http.Get("http://" + ln.Addr().String() + "/healthz")
	require.NoError(t, err)
	_ = resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)

	cancel()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for graceful shutdown")
	}
}

func TestServerRateLimitingAPIAndAuth(t *testing.T) {
	cfg := testConfig()
	cfg.RateLimitRPS = 10
	cfg.RateLimitBurst = 20
	cfg.AuthRateLimitRPS = 0.5
	cfg.AuthRateLimitBurst = 1

	tm, err := auth.NewTokenManager("test-rate-limit-secret-32-bytes!!", "c3-test", 15*time.Minute)
	require.NoError(t, err)

	srv := httpserver.New(cfg, zap.NewNop())
	huma.Register(srv.API(), huma.Operation{
		OperationID: "mock-token",
		Method:      http.MethodPost,
		Path:        "/api/v1/auth/token",
	}, func(_ context.Context, _ *struct{}) (*struct{}, error) {
		return nil, nil
	})

	protected := auth.RequireBearerAuth(srv.API(), tm)
	protected.UseMiddleware(httpserver.NewPrincipalRateLimiter(srv.API(), 1, 2))
	huma.Register(protected, huma.Operation{
		OperationID: "ping-api",
		Method:      http.MethodGet,
		Path:        "/api/v1/ping",
	}, func(_ context.Context, _ *struct{}) (*struct{}, error) {
		return nil, nil
	})

	// 1. Auth token endpoint keys strictly on IP: burst=1, 2nd request -> 429 even with forged random Bearer header.
	req1 := httptest.NewRequest(http.MethodPost, "/api/v1/auth/token", nil)
	req1.RemoteAddr = "203.0.113.10:1234"
	req1.Header.Set(echo.HeaderAuthorization, "Bearer forged-random-1")
	rec1 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec1, req1)
	require.Equal(t, http.StatusNoContent, rec1.Code)

	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/auth/token", nil)
	req2.RemoteAddr = "203.0.113.10:1234"
	req2.Header.Set(echo.HeaderAuthorization, "Bearer forged-random-2")
	rec2 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec2, req2)
	require.Equal(t, http.StatusTooManyRequests, rec2.Code)
	assert.NotEmpty(t, rec2.Header().Get("Retry-After"))
	assert.Contains(t, rec2.Header().Get(echo.HeaderContentType), "application/problem+json")

	// 2. Post-auth principal rate limiter keys on verified JWT UserID (burst=2 per user).
	aliceToken1, _, err := tm.Issue("alice", "member")
	require.NoError(t, err)
	aliceToken2, _, err := tm.Issue("alice", "member")
	require.NoError(t, err)
	bobToken, _, err := tm.Issue("bob", "member")
	require.NoError(t, err)

	for i := range 2 {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/ping", nil)
		req.RemoteAddr = "203.0.113.20:5678"
		req.Header.Set(echo.HeaderAuthorization, "Bearer "+aliceToken1)
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		require.Equal(t, http.StatusNoContent, rec.Code, "attempt %d should succeed", i+1)
		assert.Equal(t, "2", rec.Header().Get("X-RateLimit-Limit"))
	}

	// Second JWT for the SAME verified user ("alice") shares alice's bucket -> 429.
	overReq := httptest.NewRequest(http.MethodGet, "/api/v1/ping", nil)
	overReq.RemoteAddr = "203.0.113.20:5678"
	overReq.Header.Set(echo.HeaderAuthorization, "Bearer "+aliceToken2)
	overRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(overRec, overReq)
	require.Equal(t, http.StatusTooManyRequests, overRec.Code)
	assert.NotEmpty(t, overRec.Header().Get("Retry-After"))
	assert.Contains(t, overRec.Header().Get(echo.HeaderContentType), "application/problem+json")

	// Distinct verified principal ("bob") on the SAME IP is NOT blocked by alice's bucket.
	bobReq := httptest.NewRequest(http.MethodGet, "/api/v1/ping", nil)
	bobReq.RemoteAddr = "203.0.113.20:5678"
	bobReq.Header.Set(echo.HeaderAuthorization, "Bearer "+bobToken)
	bobRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(bobRec, bobReq)
	require.Equal(t, http.StatusNoContent, bobRec.Code)

	// 3. /healthz is skipped by rate limiting so liveness probes never get throttled.
	healthReq := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	healthReq.RemoteAddr = "203.0.113.10:1234"
	healthRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(healthRec, healthReq)
	require.Equal(t, http.StatusOK, healthRec.Code)
}

func TestServerTrustProxyHeadersResistsXFFSpoofingAndEmitsHSTS(t *testing.T) {
	cfg := config.Config{
		AppEnv:             "production",
		BodyLimit:          "1M",
		CORSAllowOrigins:   []string{"https://app.tinwritescode.xyz"},
		RequestTimeout:     5 * time.Second,
		AuthRateLimitRPS:   1,
		AuthRateLimitBurst: 1,
		TrustProxyHeaders:  true,
	}
	srv := httpserver.New(cfg, zap.NewNop())
	huma.Register(srv.API(), huma.Operation{
		OperationID: "mock-token-proxy",
		Method:      http.MethodPost,
		Path:        "/api/v1/auth/token",
	}, func(_ context.Context, _ *struct{}) (*struct{}, error) {
		return nil, nil
	})

	// Simulate Railway CGNAT edge proxy (100.64.0.10) forwarding a client who tries to spoof
	// different leftmost X-Forwarded-For IPs while the real client IP (203.0.113.5) stays rightmost.
	req1 := httptest.NewRequest(http.MethodPost, "/api/v1/auth/token", nil)
	req1.RemoteAddr = "100.64.0.10:44321"
	req1.Header.Set("X-Forwarded-For", "1.2.3.4, 203.0.113.5")
	req1.Header.Set("X-Forwarded-Proto", "https")
	rec1 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec1, req1)
	require.Equal(t, http.StatusNoContent, rec1.Code)
	assert.Contains(t, rec1.Header().Get("Strict-Transport-Security"), "max-age=31536000")

	// Different spoofed leftmost IP, SAME real client IP -> must hit the same rate-limit bucket (429).
	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/auth/token", nil)
	req2.RemoteAddr = "100.64.0.10:44322"
	req2.Header.Set("X-Forwarded-For", "5.6.7.8, 203.0.113.5")
	req2.Header.Set("X-Forwarded-Proto", "https")
	rec2 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec2, req2)
	require.Equal(t, http.StatusTooManyRequests, rec2.Code)
}
