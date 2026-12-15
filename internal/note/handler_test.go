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
	handler := note.NewHandler(svc)
	handler.RegisterRoutes(srv.Echo().Group("/api/v1/notes"))
	return srv
}

func TestNotesHTTPCRUD(t *testing.T) {
	srv := newTestServer()

	// 1. Validation error on missing title -> 422 via go-playground/validator
	badReq := httptest.NewRequest(http.MethodPost, "/api/v1/notes", bytes.NewBufferString(`{"title":""}`))
	badReq.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	badRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(badRec, badReq)
	require.Equal(t, http.StatusUnprocessableEntity, badRec.Code)

	// 2. Create note -> 201
	createReq := httptest.NewRequest(http.MethodPost, "/api/v1/notes",
		bytes.NewBufferString(`{"title":"Architecture","body":"SoC + DRY + Battle-Tested Stack"}`))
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

	// 4. Invalid UUID path param -> 400
	invalidIDReq := httptest.NewRequest(http.MethodGet, "/api/v1/notes/not-a-uuid", nil)
	invalidIDRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(invalidIDRec, invalidIDReq)
	require.Equal(t, http.StatusBadRequest, invalidIDRec.Code)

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
