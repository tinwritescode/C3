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
	cfg.RateLimitRPS = 1
	cfg.RateLimitBurst = 2
	cfg.AuthRateLimitRPS = 0.5
	cfg.AuthRateLimitBurst = 1

	srv := httpserver.New(cfg, zap.NewNop())
	huma.Register(srv.API(), huma.Operation{
		OperationID: "ping-api",
		Method:      http.MethodGet,
		Path:        "/api/v1/ping",
	}, func(_ context.Context, _ *struct{}) (*struct{}, error) {
		return nil, nil
	})
	huma.Register(srv.API(), huma.Operation{
		OperationID: "mock-token",
		Method:      http.MethodPost,
		Path:        "/api/v1/auth/token",
	}, func(_ context.Context, _ *struct{}) (*struct{}, error) {
		return nil, nil
	})

	// 1. Auth token endpoint allows burst=1, 2nd immediate request -> 429 + Retry-After + Problem Details.
	req1 := httptest.NewRequest(http.MethodPost, "/api/v1/auth/token", nil)
	req1.RemoteAddr = "203.0.113.10:1234"
	rec1 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec1, req1)
	require.Equal(t, http.StatusNoContent, rec1.Code)

	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/auth/token", nil)
	req2.RemoteAddr = "203.0.113.10:1234"
	rec2 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec2, req2)
	require.Equal(t, http.StatusTooManyRequests, rec2.Code)
	assert.NotEmpty(t, rec2.Header().Get("Retry-After"))
	assert.Contains(t, rec2.Header().Get(echo.HeaderContentType), "application/problem+json")

	// 2. General API allows burst=2 for a distinct IP, 3rd immediate request -> 429.
	for i := range 2 {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/ping", nil)
		req.RemoteAddr = "203.0.113.20:5678"
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		require.Equal(t, http.StatusNoContent, rec.Code, "attempt %d should succeed", i+1)
	}
	overReq := httptest.NewRequest(http.MethodGet, "/api/v1/ping", nil)
	overReq.RemoteAddr = "203.0.113.20:5678"
	overRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(overRec, overReq)
	require.Equal(t, http.StatusTooManyRequests, overRec.Code)
	assert.NotEmpty(t, overRec.Header().Get("Retry-After"))

	// 3. /healthz is skipped by rate limiting so liveness probes never get throttled.
	healthReq := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	healthReq.RemoteAddr = "203.0.113.20:5678"
	healthRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(healthRec, healthReq)
	require.Equal(t, http.StatusOK, healthRec.Code)
}
