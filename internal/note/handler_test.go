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
	"github.com/tinwritescode/C3/internal/platform/httpserver"
)

func newTestServer() *httpserver.Server {
	cfg := config.Config{
		AppEnv:           "development",
		BodyLimit:        "1M",
		CORSAllowOrigins: []string{"*"},
		RequestTimeout:   5 * time.Second,
	}
	srv := httpserver.New(cfg, zap.NewNop())
	repo := note.NewMemoryRepository()
	svc := note.NewService(repo, zap.NewNop())
	handler := note.NewHandler(svc, zap.NewNop())
	handler.RegisterRoutes(srv.API())
	return srv
}

func TestNotesHTTPCRUDAndOpenAPISpec(t *testing.T) {
	srv := newTestServer()

	// 0. OpenAPI 3.1 spec documents note endpoints automatically.
	specReq := httptest.NewRequest(http.MethodGet, "/openapi.json", nil)
	specRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(specRec, specReq)
	require.Equal(t, http.StatusOK, specRec.Code)
	assert.Contains(t, specRec.Body.String(), "/api/v1/notes")
	assert.Contains(t, specRec.Body.String(), "/api/v1/notes/{id}")

	// 1. Validation error on missing title -> 422 Problem Details via Huma schema
	badReq := httptest.NewRequest(http.MethodPost, "/api/v1/notes", bytes.NewBufferString(`{"title":""}`))
	badReq.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	badRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(badRec, badReq)
	require.Equal(t, http.StatusUnprocessableEntity, badRec.Code)

	// 2. Create note -> 201
	createReq := httptest.NewRequest(http.MethodPost, "/api/v1/notes",
		bytes.NewBufferString(`{"title":"Architecture","body":"Echo + Huma + Scalar + Zap"}`))
	createReq.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	createRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(createRec, createReq)
	require.Equal(t, http.StatusCreated, createRec.Code)

	var created note.Note
	require.NoError(t, json.Unmarshal(createRec.Body.Bytes(), &created))
	assert.Equal(t, "Architecture", created.Title)

	// 3. Get note -> 200
	getReq := httptest.NewRequest(http.MethodGet, "/api/v1/notes/"+created.ID.String(), nil)
	getRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(getRec, getReq)
	require.Equal(t, http.StatusOK, getRec.Code)

	// 4. Invalid UUID path param -> 422 (validated by Huma format:"uuid" schema)
	invalidIDReq := httptest.NewRequest(http.MethodGet, "/api/v1/notes/not-a-uuid", nil)
	invalidIDRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(invalidIDRec, invalidIDReq)
	require.Equal(t, http.StatusUnprocessableEntity, invalidIDRec.Code)

	// 5. Delete note -> 204
	delReq := httptest.NewRequest(http.MethodDelete, "/api/v1/notes/"+created.ID.String(), nil)
	delRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(delRec, delReq)
	require.Equal(t, http.StatusNoContent, delRec.Code)

	// 6. Get deleted note -> 404
	missingReq := httptest.NewRequest(http.MethodGet, "/api/v1/notes/"+created.ID.String(), nil)
	missingRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(missingRec, missingReq)
	require.Equal(t, http.StatusNotFound, missingRec.Code)
}
