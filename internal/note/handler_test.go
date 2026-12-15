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

	// 3. Create note -> 201
	createReq := httptest.NewRequest(http.MethodPost, "/api/v1/notes",
		bytes.NewBufferString(`{"title":"Architecture","body":"Echo + Huma + Scalar + JWT + sqlc"}`))
	createReq.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	createReq.Header.Set(echo.HeaderAuthorization, authHeader)
	createRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(createRec, createReq)
	require.Equal(t, http.StatusCreated, createRec.Code)

	var created note.Note
	require.NoError(t, json.Unmarshal(createRec.Body.Bytes(), &created))
	assert.Equal(t, "Architecture", created.Title)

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
}
