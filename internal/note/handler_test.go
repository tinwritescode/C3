package note_test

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
	"github.com/tinwritescode/C3/internal/note"
	"github.com/tinwritescode/C3/internal/platform/auth"
	"github.com/tinwritescode/C3/internal/platform/httpserver"
	"github.com/tinwritescode/C3/internal/platform/idempotency"
	"github.com/tinwritescode/C3/internal/platform/pagination"
)

func newTestServer(t *testing.T) (*httpserver.Server, string) {
	t.Helper()

	cfg := config.Config{
		AppEnv:           "development",
		BodyLimit:        "1M",
		CORSAllowOrigins: []string{"*"},
		RequestTimeout:   5 * time.Second,
		JWTSecret:        "test-note-jwt-secret-32-bytes-min!",
		JWTIssuer:        "c3-test",
		JWTTTL:           15 * time.Minute,
	}
	tm, err := auth.NewTokenManager(cfg.JWTSecret, cfg.JWTIssuer, cfg.JWTTTL)
	require.NoError(t, err)

	srv := httpserver.New(cfg, zap.NewNop())
	protectedAPI := auth.RequireBearerAuth(srv.API(), tm)
	protectedAPI.UseMiddleware(idempotency.Middleware(srv.API(), idempotency.NewMemoryStore(), time.Hour, zap.NewNop()))
	repo := note.NewMemoryRepository()
	svc := note.NewService(repo, zap.NewNop())
	handler := note.NewHandler(svc, zap.NewNop())
	handler.RegisterRoutes(protectedAPI)

	token, _, err := tm.Issue("demo", "member")
	require.NoError(t, err)

	return srv, "Bearer " + token
}

func TestNotesHTTPCRUDAndOpenAPISpec(t *testing.T) {
	srv, authHeader := newTestServer(t)

	// 0. OpenAPI 3.1 spec documents note endpoints with bearerAuth security automatically.
	specReq := httptest.NewRequest(http.MethodGet, "/openapi.json", nil)
	specRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(specRec, specReq)
	require.Equal(t, http.StatusOK, specRec.Code)

	var spec map[string]any
	require.NoError(t, json.Unmarshal(specRec.Body.Bytes(), &spec))
	paths := spec["paths"].(map[string]any)
	require.Contains(t, paths, "/api/v1/notes")
	require.Contains(t, paths, "/api/v1/notes/{id}")
	listOp := paths["/api/v1/notes"].(map[string]any)["get"].(map[string]any)
	assert.NotEmpty(t, listOp["security"])

	// 1. Unauthenticated request is rejected with 401 by echo-jwt/v4.
	unauthReq := httptest.NewRequest(http.MethodGet, "/api/v1/notes", nil)
	unauthRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(unauthRec, unauthReq)
	require.Equal(t, http.StatusUnauthorized, unauthRec.Code)

	// 2. Validation error on missing title -> 422 Problem Details via Huma schema
	badReq := httptest.NewRequest(http.MethodPost, "/api/v1/notes", bytes.NewBufferString(`{"title":""}`))
	badReq.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	badReq.Header.Set(echo.HeaderAuthorization, authHeader)
	badRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(badRec, badReq)
	require.Equal(t, http.StatusUnprocessableEntity, badRec.Code)

	// 3. Create note with Idempotency-Key -> 201, replay returns identical ID
	createReq := httptest.NewRequest(http.MethodPost, "/api/v1/notes",
		bytes.NewBufferString(`{"title":"Architecture","body":"Echo + Huma + Scalar + JWT + sqlc"}`))
	createReq.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	createReq.Header.Set(echo.HeaderAuthorization, authHeader)
	createReq.Header.Set(idempotency.HeaderName, "note-create-key-1")
	createRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(createRec, createReq)
	require.Equal(t, http.StatusCreated, createRec.Code)

	var created note.Note
	require.NoError(t, json.Unmarshal(createRec.Body.Bytes(), &created))
	assert.Equal(t, "Architecture", created.Title)
	assert.Equal(t, int32(1), created.Version)
	assert.Equal(t, `"1"`, createRec.Header().Get("ETag"))

	// Replay with RFC 9651 quoted Structured Field string (`"note-create-key-1"`)
	replayReq := httptest.NewRequest(http.MethodPost, "/api/v1/notes",
		bytes.NewBufferString(`{"title":"Architecture","body":"Echo + Huma + Scalar + JWT + sqlc"}`))
	replayReq.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	replayReq.Header.Set(echo.HeaderAuthorization, authHeader)
	replayReq.Header.Set(idempotency.HeaderName, `"note-create-key-1"`)
	replayRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(replayRec, replayReq)
	require.Equal(t, http.StatusCreated, replayRec.Code)
	assert.Equal(t, "true", replayRec.Header().Get(idempotency.ReplayedHeader))

	var replayed note.Note
	require.NoError(t, json.Unmarshal(replayRec.Body.Bytes(), &replayed))
	assert.Equal(t, created.ID, replayed.ID)

	// 3b. PATCH using RFC 9110 If-Match: "1" -> 200 OK with new ETag "2"
	patchReq := httptest.NewRequest(http.MethodPatch, "/api/v1/notes/"+created.ID.String(),
		bytes.NewBufferString(`{"title":"Architecture v2","body":"Updated via If-Match"}`))
	patchReq.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	patchReq.Header.Set(echo.HeaderAuthorization, authHeader)
	patchReq.Header.Set("If-Match", `"1"`)
	patchRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(patchRec, patchReq)
	require.Equal(t, http.StatusOK, patchRec.Code)
	assert.Equal(t, `"2"`, patchRec.Header().Get("ETag"))

	var updated note.Note
	require.NoError(t, json.Unmarshal(patchRec.Body.Bytes(), &updated))
	assert.Equal(t, int32(2), updated.Version)
	assert.Equal(t, "Architecture v2", updated.Title)

	// 3c. Stale If-Match: "1" -> RFC 9110 412 Precondition Failed
	staleIfMatchReq := httptest.NewRequest(http.MethodPatch, "/api/v1/notes/"+created.ID.String(),
		bytes.NewBufferString(`{"title":"Stale If-Match"}`))
	staleIfMatchReq.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	staleIfMatchReq.Header.Set(echo.HeaderAuthorization, authHeader)
	staleIfMatchReq.Header.Set("If-Match", `"1"`)
	staleIfMatchRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(staleIfMatchRec, staleIfMatchReq)
	require.Equal(t, http.StatusPreconditionFailed, staleIfMatchRec.Code)

	// 3d. Missing both If-Match and version -> RFC 6585 428 Precondition Required
	noPrecondReq := httptest.NewRequest(http.MethodPatch, "/api/v1/notes/"+created.ID.String(),
		bytes.NewBufferString(`{"title":"No Precondition"}`))
	noPrecondReq.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	noPrecondReq.Header.Set(echo.HeaderAuthorization, authHeader)
	noPrecondRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(noPrecondRec, noPrecondReq)
	require.Equal(t, http.StatusPreconditionRequired, noPrecondRec.Code)

	// 3e. Stale body version fallback -> 409 Conflict
	staleReq := httptest.NewRequest(http.MethodPatch, "/api/v1/notes/"+created.ID.String(),
		bytes.NewBufferString(`{"title":"Stale overwrite","version":1}`))
	staleReq.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	staleReq.Header.Set(echo.HeaderAuthorization, authHeader)
	staleRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(staleRec, staleReq)
	require.Equal(t, http.StatusConflict, staleRec.Code)

	// 4. Get note -> 200
	getReq := httptest.NewRequest(http.MethodGet, "/api/v1/notes/"+created.ID.String(), nil)
	getReq.Header.Set(echo.HeaderAuthorization, authHeader)
	getRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(getRec, getReq)
	require.Equal(t, http.StatusOK, getRec.Code)

	// 5. Invalid UUID path param -> 422 (validated by Huma format:"uuid" schema)
	invalidIDReq := httptest.NewRequest(http.MethodGet, "/api/v1/notes/not-a-uuid", nil)
	invalidIDReq.Header.Set(echo.HeaderAuthorization, authHeader)
	invalidIDRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(invalidIDRec, invalidIDReq)
	require.Equal(t, http.StatusUnprocessableEntity, invalidIDRec.Code)

	// 6. Delete note -> 204
	delReq := httptest.NewRequest(http.MethodDelete, "/api/v1/notes/"+created.ID.String(), nil)
	delReq.Header.Set(echo.HeaderAuthorization, authHeader)
	delRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(delRec, delReq)
	require.Equal(t, http.StatusNoContent, delRec.Code)

	// 7. Get deleted note -> 404
	missingReq := httptest.NewRequest(http.MethodGet, "/api/v1/notes/"+created.ID.String(), nil)
	missingReq.Header.Set(echo.HeaderAuthorization, authHeader)
	missingRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(missingRec, missingReq)
	require.Equal(t, http.StatusNotFound, missingRec.Code)

	// 8. Cursor pagination: create 3 notes, fetch page 1 (limit=2) then page 2 via next_cursor.
	for _, title := range []string{"First", "Second", "Third"} {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/notes",
			bytes.NewBufferString(`{"title":"`+title+`"}`))
		req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		req.Header.Set(echo.HeaderAuthorization, authHeader)
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		require.Equal(t, http.StatusCreated, rec.Code)
	}

	page1Req := httptest.NewRequest(http.MethodGet, "/api/v1/notes?limit=2", nil)
	page1Req.Header.Set(echo.HeaderAuthorization, authHeader)
	page1Rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(page1Rec, page1Req)
	require.Equal(t, http.StatusOK, page1Rec.Code)

	var page1 pagination.CursorPage[note.Note]
	require.NoError(t, json.Unmarshal(page1Rec.Body.Bytes(), &page1))
	require.Len(t, page1.Items, 2)
	assert.True(t, page1.HasMore)
	assert.Equal(t, 2, page1.Limit)
	require.NotEmpty(t, page1.NextCursor)
	assert.Contains(t, page1Rec.Header().Get("Link"), `rel="next"`)

	page2Req := httptest.NewRequest(http.MethodGet, "/api/v1/notes?limit=2&cursor="+page1.NextCursor, nil)
	page2Req.Header.Set(echo.HeaderAuthorization, authHeader)
	page2Rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(page2Rec, page2Req)
	require.Equal(t, http.StatusOK, page2Rec.Code)

	var page2 pagination.CursorPage[note.Note]
	require.NoError(t, json.Unmarshal(page2Rec.Body.Bytes(), &page2))
	require.Len(t, page2.Items, 1)
	assert.False(t, page2.HasMore)
	assert.Empty(t, page2.NextCursor)
	assert.NotEqual(t, page1.Items[1].ID, page2.Items[0].ID)

	// 9. Invalid cursor -> 400 Problem Details
	badCurReq := httptest.NewRequest(http.MethodGet, "/api/v1/notes?cursor=not-valid-base64!!!", nil)
	badCurReq.Header.Set(echo.HeaderAuthorization, authHeader)
	badCurRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(badCurRec, badCurReq)
	require.Equal(t, http.StatusBadRequest, badCurRec.Code)
}
