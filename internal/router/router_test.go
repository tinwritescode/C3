package router_test

import (
	"reflect"
	"testing"

	"github.com/tinwritescode/C3/internal/router"
)

func TestRouterMatch(t *testing.T) {
	r := router.New[string]()
	r.Add("GET", "/", "root")
	r.Add("GET", "/notes", "list-notes")
	r.Add("POST", "/notes", "create-note")
	r.Add("GET", "/notes/archived", "archived-notes")
	r.Add("GET", "/notes/:id", "get-note")
	r.Add("DELETE", "/notes/:id", "delete-note")
	r.Add("GET", "/notes/:id/comments/:commentID", "get-comment")
	r.Add("GET", "/assets/*filepath", "serve-asset")

	tests := []struct {
		name        string
		method      string
		path        string
		wantFound   bool
		wantHandler string
		wantParams  map[string]string
		wantAllowed []string
	}{
		{
			name:        "root path",
			method:      "GET",
			path:        "/",
			wantFound:   true,
			wantHandler: "root",
		},
		{
			name:        "static route beats param route",
			method:      "GET",
			path:        "/notes/archived",
			wantFound:   true,
			wantHandler: "archived-notes",
		},
		{
			name:        "named parameter",
			method:      "GET",
			path:        "/notes/42",
			wantFound:   true,
			wantHandler: "get-note",
			wantParams:  map[string]string{"id": "42"},
		},
		{
			name:        "nested named parameters",
			method:      "GET",
			path:        "/notes/42/comments/99",
			wantFound:   true,
			wantHandler: "get-comment",
			wantParams:  map[string]string{"id": "42", "commentID": "99"},
		},
		{
			name:        "wildcard catch-all",
			method:      "GET",
			path:        "/assets/js/app/main.js",
			wantFound:   true,
			wantHandler: "serve-asset",
			wantParams:  map[string]string{"filepath": "js/app/main.js"},
		},
		{
			name:        "method not allowed returns sorted allowed methods",
			method:      "PUT",
			path:        "/notes/42",
			wantFound:   false,
			wantParams:  map[string]string{"id": "42"},
			wantAllowed: []string{"DELETE", "GET"},
		},
		{
			name:      "not found",
			method:    "GET",
			path:      "/does/not/exist",
			wantFound: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := r.Match(tc.method, tc.path)
			if got.Found != tc.wantFound {
				t.Fatalf("Found = %v, want %v", got.Found, tc.wantFound)
			}
			if got.Handler != tc.wantHandler {
				t.Fatalf("Handler = %q, want %q", got.Handler, tc.wantHandler)
			}
			if !reflect.DeepEqual(got.Params, tc.wantParams) {
				t.Fatalf("Params = %v, want %v", got.Params, tc.wantParams)
			}
			if !reflect.DeepEqual(got.AllowedMethods, tc.wantAllowed) {
				t.Fatalf("AllowedMethods = %v, want %v", got.AllowedMethods, tc.wantAllowed)
			}
		})
	}
}

func TestRouterAddValidationPanics(t *testing.T) {
	tests := []struct {
		name string
		fn   func(*router.Router[string])
	}{
		{
			name: "empty method",
			fn:   func(r *router.Router[string]) { r.Add("", "/notes", "h") },
		},
		{
			name: "missing leading slash",
			fn:   func(r *router.Router[string]) { r.Add("GET", "notes", "h") },
		},
		{
			name: "duplicate route",
			fn: func(r *router.Router[string]) {
				r.Add("GET", "/notes", "h1")
				r.Add("GET", "/notes", "h2")
			},
		},
		{
			name: "conflicting param names",
			fn: func(r *router.Router[string]) {
				r.Add("GET", "/notes/:id", "h1")
				r.Add("DELETE", "/notes/:noteID", "h2")
			},
		},
		{
			name: "wildcard not at end",
			fn:   func(r *router.Router[string]) { r.Add("GET", "/assets/*path/more", "h") },
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Fatalf("expected panic for %s, got none", tc.name)
				}
			}()
			tc.fn(router.New[string]())
		})
	}
}
