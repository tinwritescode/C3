package middleware_test

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/tinwritescode/C3"
	"github.com/tinwritescode/C3/middleware"
)

func TestMiddlewareStackRequestIDLoggerAndRecover(t *testing.T) {
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, nil))

	app := c3.New(c3.WithLogger(logger))
	app.Use(
		middleware.RequestID(),
		middleware.Logger(),
		middleware.Recover(),
	)

	app.GET("/ok", func(c *c3.Context) error {
		return c.JSON(http.StatusOK, map[string]string{
			"request_id": middleware.GetRequestID(c.Context()),
		})
	})
	app.GET("/panic", func(c *c3.Context) error {
		panic("unexpected nil pointer")
	})

	t.Run("preserves incoming X-Request-ID and logs status 200", func(t *testing.T) {
		logBuf.Reset()
		req := httptest.NewRequest(http.MethodGet, "/ok", nil)
		req.Header.Set("X-Request-ID", "trace-abc-123")
		rec := httptest.NewRecorder()

		app.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if got := rec.Header().Get("X-Request-ID"); got != "trace-abc-123" {
			t.Fatalf("X-Request-ID = %q, want trace-abc-123", got)
		}
		if !strings.Contains(logBuf.String(), `"status":200`) {
			t.Fatalf("expected status 200 in access log, got: %s", logBuf.String())
		}
	})

	t.Run("recovers panic into 500 JSON and logs status 500", func(t *testing.T) {
		logBuf.Reset()
		req := httptest.NewRequest(http.MethodGet, "/panic", nil)
		rec := httptest.NewRecorder()

		app.ServeHTTP(rec, req)

		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
		var errResp c3.ErrorResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &errResp); err != nil {
			t.Fatalf("invalid error JSON: %v", err)
		}
		if errResp.Error.Code != "internal_error" || errResp.Error.RequestID == "" {
			t.Fatalf("unexpected error payload: %+v", errResp)
		}
		if !strings.Contains(logBuf.String(), `"status":500`) {
			t.Fatalf("expected status 500 in access log, got: %s", logBuf.String())
		}
	})
}

func TestCORSMiddleware(t *testing.T) {
	app := c3.New()
	app.Use(middleware.CORS(middleware.CORSConfig{
		AllowOrigins: []string{"https://app.example.com"},
	}))
	app.GET("/ping", func(c *c3.Context) error {
		return c.Text(http.StatusOK, "pong")
	})

	req := httptest.NewRequest(http.MethodOptions, "/ping", nil)
	req.Header.Set("Origin", "https://app.example.com")
	rec := httptest.NewRecorder()

	app.ServeHTTP(rec, req)

	if rec.Code != http.StatusNoContent {
		t.Fatalf("preflight status = %d, want 204", rec.Code)
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "https://app.example.com" {
		t.Fatalf("Access-Control-Allow-Origin = %q, want https://app.example.com", got)
	}
	if got := rec.Header().Get("Vary"); got != "Origin" {
		t.Fatalf("Vary = %q, want Origin", got)
	}
}

func TestTimeoutMiddleware(t *testing.T) {
	app := c3.New()
	app.Use(middleware.Timeout(50 * time.Millisecond))
	app.GET("/deadline", func(c *c3.Context) error {
		if _, ok := c.Context().Deadline(); !ok {
			return c3.ErrInternal(nil)
		}
		return c.NoContent()
	})

	req := httptest.NewRequest(http.MethodGet, "/deadline", nil)
	rec := httptest.NewRecorder()
	app.ServeHTTP(rec, req)

	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204", rec.Code)
	}
}
