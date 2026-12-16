package idempotency_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/tinwritescode/C3/internal/config"
	"github.com/tinwritescode/C3/internal/platform/database"
	"github.com/tinwritescode/C3/internal/platform/httpserver"
	"github.com/tinwritescode/C3/internal/platform/idempotency"
	"github.com/tinwritescode/C3/migrations"
)

type createItemInput struct {
	Body struct {
		Name string `json:"name" required:"true"`
	}
}

type createItemOutput struct {
	ETag string `header:"ETag"`
	Body struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
}

func TestIdempotencyMiddlewareReplayConflictAndPayloadMismatch(t *testing.T) {
	cfg := config.Config{
		AppEnv:           "development",
		BodyLimit:        "1M",
		CORSAllowOrigins: []string{"*"},
		RequestTimeout:   5 * time.Second,
	}
	srv := httpserver.New(cfg, zap.NewNop())
	store := idempotency.NewMemoryStore()

	group := huma.NewGroup(srv.API(), "/items")
	group.UseMiddleware(idempotency.Middleware(srv.API(), store, time.Hour, zap.NewNop()))

	var calls atomic.Int32
	huma.Register(group, huma.Operation{
		OperationID:   "create-item",
		Method:        http.MethodPost,
		Path:          "",
		DefaultStatus: http.StatusCreated,
	}, func(_ context.Context, input *createItemInput) (*createItemOutput, error) {
		calls.Add(1)
		resp := &createItemOutput{ETag: `"1"`}
		resp.Body.ID = uuid.NewString()
		resp.Body.Name = input.Body.Name
		return resp, nil
	})

	key := strings.Repeat("k", 128) // Max-length 128-char key wrapped in RFC 9651 quotes -> 130 raw chars.

	// 1. First request creates the item (calls = 1) and returns strong ETag.
	req1 := httptest.NewRequest(http.MethodPost, "/items", bytes.NewBufferString(`{"name":"Order #1"}`))
	req1.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	req1.Header.Set(idempotency.HeaderName, `"`+key+`"`)
	rec1 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec1, req1)
	require.Equal(t, http.StatusCreated, rec1.Code)
	assert.Empty(t, rec1.Header().Get(idempotency.ReplayedHeader))
	assert.Equal(t, `"1"`, rec1.Header().Get("ETag"))
	assert.Equal(t, int32(1), calls.Load())

	var firstBody map[string]any
	require.NoError(t, json.Unmarshal(rec1.Body.Bytes(), &firstBody))

	// 2. Retried request replays exact ID AND preserves ETag without re-invoking handler.
	req2 := httptest.NewRequest(http.MethodPost, "/items", bytes.NewBufferString(`{"name":"Order #1"}`))
	req2.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	req2.Header.Set(idempotency.HeaderName, key)
	rec2 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec2, req2)
	require.Equal(t, http.StatusCreated, rec2.Code)
	assert.Equal(t, "true", rec2.Header().Get(idempotency.ReplayedHeader))
	assert.Equal(t, `"1"`, rec2.Header().Get("ETag"))
	assert.Equal(t, int32(1), calls.Load())

	var secondBody map[string]any
	require.NoError(t, json.Unmarshal(rec2.Body.Bytes(), &secondBody))
	assert.Equal(t, firstBody["id"], secondBody["id"])

	// 3. Reusing the same key with a DIFFERENT payload -> 422 Unprocessable Entity.
	req3 := httptest.NewRequest(http.MethodPost, "/items", bytes.NewBufferString(`{"name":"Order #2"}`))
	req3.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	req3.Header.Set(idempotency.HeaderName, key)
	rec3 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec3, req3)
	require.Equal(t, http.StatusUnprocessableEntity, rec3.Code)
	assert.Equal(t, int32(1), calls.Load())

	// 4. Concurrent in-flight request with identical key + payload -> 409 Conflict.
	inFlightKey := uuid.NewString()
	payload := `{"name":"InFlight"}`
	blockCh := make(chan struct{})
	startedCh := make(chan struct{})
	huma.Register(group, huma.Operation{
		OperationID:   "create-slow",
		Method:        http.MethodPost,
		Path:          "/slow",
		DefaultStatus: http.StatusCreated,
	}, func(_ context.Context, input *createItemInput) (*createItemOutput, error) {
		close(startedCh)
		<-blockCh
		resp := &createItemOutput{ETag: `"1"`}
		resp.Body.ID = "slow-1"
		resp.Body.Name = input.Body.Name
		return resp, nil
	})

	doneCh := make(chan int, 1)
	go func() {
		slowReq := httptest.NewRequest(http.MethodPost, "/items/slow", bytes.NewBufferString(payload))
		slowReq.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		slowReq.Header.Set(idempotency.HeaderName, inFlightKey)
		slowRec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(slowRec, slowReq)
		doneCh <- slowRec.Code
	}()

	<-startedCh
	dupReq := httptest.NewRequest(http.MethodPost, "/items/slow", bytes.NewBufferString(payload))
	dupReq.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	dupReq.Header.Set(idempotency.HeaderName, inFlightKey)
	dupRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(dupRec, dupReq)
	require.Equal(t, http.StatusConflict, dupRec.Code)

	close(blockCh)
	require.Equal(t, http.StatusCreated, <-doneCh)

	// 5. Oversized streaming body with Idempotency-Key -> 413 Request Entity Too Large (not 400).
	tinyCfg := config.Config{
		AppEnv:           "development",
		BodyLimit:        "32B",
		CORSAllowOrigins: []string{"*"},
		RequestTimeout:   5 * time.Second,
	}
	tinySrv := httpserver.New(tinyCfg, zap.NewNop())
	tinyGroup := huma.NewGroup(tinySrv.API(), "/items")
	tinyGroup.UseMiddleware(idempotency.Middleware(tinySrv.API(), idempotency.NewMemoryStore(), time.Hour, zap.NewNop()))
	huma.Register(tinyGroup, huma.Operation{
		OperationID:   "create-tiny-item",
		Method:        http.MethodPost,
		Path:          "",
		DefaultStatus: http.StatusCreated,
	}, func(_ context.Context, input *createItemInput) (*createItemOutput, error) {
		resp := &createItemOutput{ETag: `"1"`}
		resp.Body.ID = uuid.NewString()
		resp.Body.Name = input.Body.Name
		return resp, nil
	})
	bigPayload := `{"name":"` + strings.Repeat("x", 128) + `"}`
	bigReq := httptest.NewRequest(http.MethodPost, "/items", bytes.NewBufferString(bigPayload))
	bigReq.ContentLength = -1 // Simulate chunked encoding so BodyLimit triggers during io.ReadAll in middleware.
	bigReq.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	bigReq.Header.Set(idempotency.HeaderName, "oversized-key-1")
	bigRec := httptest.NewRecorder()
	tinySrv.Handler().ServeHTTP(bigRec, bigReq)
	require.Equal(t, http.StatusRequestEntityTooLarge, bigRec.Code)
}

func TestPostgresStoreIntegration(t *testing.T) {
	dbURL := os.Getenv("TEST_DATABASE_URL")
	if dbURL == "" {
		t.Skip("skipping Postgres idempotency test: set TEST_DATABASE_URL to run")
	}

	ctx := context.Background()
	cfg := config.Config{
		DatabaseURL:       dbURL,
		DBMaxConns:        5,
		DBMinConns:        0,
		DBMaxConnLifetime: 5 * time.Minute,
		DBMaxConnIdleTime: 1 * time.Minute,
		DBConnectTimeout:  5 * time.Second,
	}
	pool, err := database.Connect(ctx, cfg, zap.NewNop())
	require.NoError(t, err)
	defer pool.Close()

	require.NoError(t, database.Migrate(ctx, pool, migrations.FS, zap.NewNop()))

	store := idempotency.NewPostgresStore(pool)
	key := "pg-idem-" + uuid.NewString()
	rec := idempotency.Record{
		PrincipalID: "demo",
		Key:         key,
		Method:      http.MethodPost,
		Path:        "/api/v1/notes",
		RequestHash: "abc123",
		ExpiresAt:   time.Now().UTC().Add(time.Hour),
	}

	res1, err := store.Claim(ctx, rec)
	require.NoError(t, err)
	require.True(t, res1.Acquired)

	res2, err := store.Claim(ctx, rec)
	require.NoError(t, err)
	require.False(t, res2.Acquired)
	require.NotNil(t, res2.Existing)
	assert.Equal(t, idempotency.StatusInProgress, res2.Existing.Status)

	require.NoError(t, store.Complete(ctx, "demo", key, idempotency.StoredResponse{
		StatusCode:  http.StatusCreated,
		Body:        []byte(`{"id":"1"}`),
		ContentType: "application/json",
		Headers:     map[string]string{"ETag": `"1"`},
	}))

	res3, err := store.Claim(ctx, rec)
	require.NoError(t, err)
	require.False(t, res3.Acquired)
	assert.Equal(t, idempotency.StatusCompleted, res3.Existing.Status)
	assert.Equal(t, http.StatusCreated, res3.Existing.ResponseCode)
	assert.Equal(t, `{"id":"1"}`, string(res3.Existing.ResponseBody))
	assert.Equal(t, `"1"`, res3.Existing.ResponseHeaders["ETag"])

	require.NoError(t, store.Release(ctx, "demo", key))
}
