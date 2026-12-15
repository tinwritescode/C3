package c3_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/tinwritescode/C3"
)

func quietLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

type createItemRequest struct {
	Name string `json:"name"`
}

func (r createItemRequest) Validate() error {
	if strings.TrimSpace(r.Name) == "" {
		return c3.ErrValidation("invalid input", map[string]string{"name": "must not be empty"})
	}
	return nil
}

func TestAppRoutingGroupsAndMiddlewareOrder(t *testing.T) {
	var trace []string
	record := func(tag string) c3.Middleware {
		return func(next c3.HandlerFunc) c3.HandlerFunc {
			return func(c *c3.Context) error {
				trace = append(trace, "before:"+tag)
				err := next(c)
				trace = append(trace, "after:"+tag)
				return err
			}
		}
	}

	app := c3.New(c3.WithLogger(quietLogger()))
	app.Use(record("global"))

	api := app.Group("/api", record("api"))
	v1 := api.Group("/v1", record("v1"))
	v1.GET("/items/:id", func(c *c3.Context) error {
		trace = append(trace, "handler")
		return c.JSON(http.StatusOK, map[string]string{
			"id":   c.Param("id"),
			"sort": c.QueryDefault("sort", "asc"),
		})
	}, record("route"))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/items/123", nil)
	rec := httptest.NewRecorder()
	app.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body = %s", rec.Code, http.StatusOK, rec.Body.String())
	}

	wantTrace := []string{
		"before:global", "before:api", "before:v1", "before:route",
		"handler",
		"after:route", "after:v1", "after:api", "after:global",
	}
	if strings.Join(trace, ",") != strings.Join(wantTrace, ",") {
		t.Fatalf("trace = %v, want %v", trace, wantTrace)
	}

	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("invalid json response: %v", err)
	}
	if body["id"] != "123" || body["sort"] != "asc" {
		t.Fatalf("unexpected body: %v", body)
	}
}

func TestAppBindAndCentralizedErrorHandling(t *testing.T) {
	app := c3.New(c3.WithLogger(quietLogger()))
	app.POST("/items", func(c *c3.Context) error {
		var req createItemRequest
		if err := c.Bind(&req); err != nil {
			return err
		}
		return c.JSON(http.StatusCreated, req)
	})
	app.GET("/boom", func(c *c3.Context) error {
		return errors.New("sensitive db password leaked")
	})

	tests := []struct {
		name         string
		method       string
		path         string
		body         string
		wantStatus   int
		wantCode     string
		mustNotMatch string
	}{
		{
			name:       "valid payload",
			method:     http.MethodPost,
			path:       "/items",
			body:       `{"name":"widget"}`,
			wantStatus: http.StatusCreated,
		},
		{
			name:       "validation failure returns 422",
			method:     http.MethodPost,
			path:       "/items",
			body:       `{"name":"   "}`,
			wantStatus: http.StatusUnprocessableEntity,
			wantCode:   "validation_failed",
		},
		{
			name:       "unknown JSON field rejected",
			method:     http.MethodPost,
			path:       "/items",
			body:       `{"name":"widget","extra":true}`,
			wantStatus: http.StatusBadRequest,
			wantCode:   "bad_request",
		},
		{
			name:       "malformed JSON rejected",
			method:     http.MethodPost,
			path:       "/items",
			body:       `{"name":`,
			wantStatus: http.StatusBadRequest,
			wantCode:   "bad_request",
		},
		{
			name:       "method not allowed returns 405",
			method:     http.MethodGet,
			path:       "/items",
			wantStatus: http.StatusMethodNotAllowed,
			wantCode:   "method_not_allowed",
		},
		{
			name:       "unknown route returns 404",
			method:     http.MethodGet,
			path:       "/missing",
			wantStatus: http.StatusNotFound,
			wantCode:   "not_found",
		},
		{
			name:         "unexpected error masks internal message",
			method:       http.MethodGet,
			path:         "/boom",
			wantStatus:   http.StatusInternalServerError,
			wantCode:     "internal_error",
			mustNotMatch: "sensitive db password",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, bytes.NewBufferString(tc.body))
			rec := httptest.NewRecorder()
			app.ServeHTTP(rec, req)

			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d; body = %s", rec.Code, tc.wantStatus, rec.Body.String())
			}
			if tc.wantCode != "" {
				var errResp c3.ErrorResponse
				if err := json.Unmarshal(rec.Body.Bytes(), &errResp); err != nil {
					t.Fatalf("failed decoding error response: %v", err)
				}
				if errResp.Error.Code != tc.wantCode {
					t.Fatalf("error.code = %q, want %q", errResp.Error.Code, tc.wantCode)
				}
			}
			if tc.mustNotMatch != "" && strings.Contains(rec.Body.String(), tc.mustNotMatch) {
				t.Fatalf("response leaked internal error detail: %s", rec.Body.String())
			}
			if tc.wantStatus == http.StatusMethodNotAllowed && rec.Header().Get("Allow") != http.MethodPost {
				t.Fatalf("Allow header = %q, want %q", rec.Header().Get("Allow"), http.MethodPost)
			}
		})
	}
}

func TestAppServeGracefulShutdown(t *testing.T) {
	app := c3.New(
		c3.WithLogger(quietLogger()),
		c3.WithShutdownTimeout(2*time.Second),
	)
	app.GET("/health", func(c *c3.Context) error {
		return c.Text(http.StatusOK, "ok")
	})

	// Bind a random free ephemeral port on loopback so parallel tests never collide.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen failed: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan error, 1)
	go func() {
		done <- app.Serve(ctx, ln)
	}()

	resp, err := http.Get("http://" + ln.Addr().String() + "/health")
	if err != nil {
		t.Fatalf("GET /health failed: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("graceful shutdown returned error: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for graceful shutdown")
	}
}
