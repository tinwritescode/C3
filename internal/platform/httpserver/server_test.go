package httpserver_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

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

type samplePayload struct {
	Title string `json:"title" validate:"required,min=3,max=20"`
}

func TestServerBindValidateErrorsAndRecover(t *testing.T) {
	srv := httpserver.New(testConfig(), zap.NewNop())

	srv.Echo().POST("/sample", func(c echo.Context) error {
		req, err := httpserver.BindAndValidate[samplePayload](c)
		if err != nil {
			return err
		}
		return c.JSON(http.StatusCreated, req)
	})
	srv.Echo().GET("/boom", func(_ echo.Context) error {
		return errors.New("secret db connection string")
	})
	srv.Echo().GET("/panic", func(_ echo.Context) error {
		panic("unexpected crash")
	})

	t.Run("validates struct tags and returns 422 with JSON field names", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/sample", bytes.NewBufferString(`{"title":"ab"}`))
		req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		rec := httptest.NewRecorder()

		srv.Handler().ServeHTTP(rec, req)

		require.Equal(t, http.StatusUnprocessableEntity, rec.Code)
		assert.NotEmpty(t, rec.Header().Get(echo.HeaderXRequestID))

		var errResp httpserver.ErrorResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &errResp))
		assert.Equal(t, "validation_failed", errResp.Error.Code)
		details, ok := errResp.Error.Details.(map[string]any)
		require.True(t, ok)
		assert.Contains(t, details["title"], "at least 3")
	})

	t.Run("masks unexpected 500 error details from clients", func(t *testing.T) {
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
