package note_test

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/tinwritescode/C3"
	"github.com/tinwritescode/C3/examples/notes-api/internal/note"
	"github.com/tinwritescode/C3/middleware"
)

func newTestApp() *c3.App {
	app := c3.New(c3.WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil))))
	app.Use(middleware.RequestID(), middleware.Recover())

	repo := note.NewMemoryRepository()
	svc := note.NewService(repo)
	handler := note.NewHandler(svc)
	handler.RegisterRoutes(app.Group("/api/v1/notes"))

	return app
}

func TestNotesHTTPCRUD(t *testing.T) {
	app := newTestApp()

	// 1. Create note
	createReq := httptest.NewRequest(http.MethodPost, "/api/v1/notes",
		bytes.NewBufferString(`{"title":"Architecture","body":"SoC + DRY"}`))
	createRec := httptest.NewRecorder()
	app.ServeHTTP(createRec, createReq)

	if createRec.Code != http.StatusCreated {
		t.Fatalf("POST status = %d, want 201; body = %s", createRec.Code, createRec.Body.String())
	}

	var created note.Note
	if err := json.Unmarshal(createRec.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode created note: %v", err)
	}

	// 2. Fetch created note
	getReq := httptest.NewRequest(http.MethodGet, "/api/v1/notes/"+created.ID, nil)
	getRec := httptest.NewRecorder()
	app.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET status = %d, want 200", getRec.Code)
	}

	// 3. List notes
	listReq := httptest.NewRequest(http.MethodGet, "/api/v1/notes", nil)
	listRec := httptest.NewRecorder()
	app.ServeHTTP(listRec, listReq)
	if listRec.Code != http.StatusOK {
		t.Fatalf("LIST status = %d, want 200", listRec.Code)
	}

	// 4. Delete note
	delReq := httptest.NewRequest(http.MethodDelete, "/api/v1/notes/"+created.ID, nil)
	delRec := httptest.NewRecorder()
	app.ServeHTTP(delRec, delReq)
	if delRec.Code != http.StatusNoContent {
		t.Fatalf("DELETE status = %d, want 204", delRec.Code)
	}

	// 5. Fetch deleted note -> 404
	missingReq := httptest.NewRequest(http.MethodGet, "/api/v1/notes/"+created.ID, nil)
	missingRec := httptest.NewRecorder()
	app.ServeHTTP(missingRec, missingReq)
	if missingRec.Code != http.StatusNotFound {
		t.Fatalf("GET missing status = %d, want 404", missingRec.Code)
	}
}
