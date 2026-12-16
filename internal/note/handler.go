package note

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	"go.uber.org/zap"

	"github.com/tinwritescode/C3/internal/platform/auth"
	"github.com/tinwritescode/C3/internal/platform/httpserver"
	"github.com/tinwritescode/C3/internal/platform/pagination"
)

// Handler is the thin Huma v2 / Echo transport adapter for the note domain.
// Request/response structs act as the SINGLE SOURCE OF TRUTH (DRY) for:
//   - JSON decoding & path parameter parsing
//   - Runtime JSON Schema validation (RFC 9457 Problem Details on error)
//   - OpenAPI 3.1 spec & Scalar interactive documentation at /docs
type Handler struct {
	service *Service
	log     *zap.Logger
}

// NewHandler wires the transport layer to the domain service.
func NewHandler(service *Service, log *zap.Logger) *Handler {
	if log == nil {
		log = zap.NewNop()
	}
	return &Handler{
		service: service,
		log:     log,
	}
}

// RegisterRoutes mounts note operations onto a Huma API group.
func (h *Handler) RegisterRoutes(api huma.API) {
	group := huma.NewGroup(api, "/api/v1/notes")

	huma.Register(group, huma.Operation{
		OperationID: "list-notes",
		Method:      http.MethodGet,
		Path:        "",
		Summary:     "List notes (cursor paginated)",
		Description: "Returns a cursor-paginated page of notes owned by the authenticated principal. Pass next_cursor as ?cursor=... to fetch the next page.",
		Tags:        []string{"Notes"},
	}, h.list)

	huma.Register(group, huma.Operation{
		OperationID:   "create-note",
		Method:        http.MethodPost,
		Path:          "",
		Summary:       "Create a note",
		Description:   "Validates and stores a new note owned by the authenticated principal. Supports Idempotency-Key deduplication.",
		Tags:          []string{"Notes"},
		DefaultStatus: http.StatusCreated,
	}, h.create)

	huma.Register(group, huma.Operation{
		OperationID: "get-note",
		Method:      http.MethodGet,
		Path:        "/{id}",
		Summary:     "Get a note by ID",
		Description: "Fetches a single note owned by the authenticated principal.",
		Tags:        []string{"Notes"},
	}, h.get)

	huma.Register(group, huma.Operation{
		OperationID: "update-note",
		Method:      http.MethodPatch,
		Path:        "/{id}",
		Summary:     "Partially update a note (RFC 9110 ETag / If-Match optimistic locking)",
		Description: "Partially updates a note owned by the authenticated principal. Omitted fields keep their current values. Send the strong ETag in `If-Match` (supports `*` and comma-separated lists; returns 412 Precondition Failed on mismatch) or pass `version` in the body (returns 409 Conflict on mismatch).",
		Tags:        []string{"Notes"},
	}, h.update)

	huma.Register(group, huma.Operation{
		OperationID:   "delete-note",
		Method:        http.MethodDelete,
		Path:          "/{id}",
		Summary:       "Delete a note",
		Description:   "Deletes an existing note owned by the authenticated principal.",
		Tags:          []string{"Notes"},
		DefaultStatus: http.StatusNoContent,
	}, h.delete)
}

type createNoteInput struct {
	// maxLength 130 permits up to 128-char keys wrapped in RFC 9651 double quotes.
	IdempotencyKey string `header:"Idempotency-Key" maxLength:"130" example:"9b1deb4d-3b7d-4bad-9bdd-2b0d7b3dcb6d" doc:"Optional idempotency key (unquoted or RFC 9651 quoted) so retried POST requests only create the note once"`
	Body           struct {
		Title string `json:"title" minLength:"1" maxLength:"120" required:"true" example:"Master Go SoC" doc:"Short title of the note"`
		Body  string `json:"body,omitempty" maxLength:"5000" example:"Use battle-tested libraries behind clean seams." doc:"Optional markdown or text body"`
	}
}

type updateNoteInput struct {
	ID      uuid.UUID `path:"id" format:"uuid" example:"550e8400-e29b-41d4-a716-446655440000" doc:"Note UUID"`
	IfMatch string    `header:"If-Match" example:"\"1\"" doc:"RFC 9110 strong ETag (e.g. \"1\", \"1\", \"2\", or *) matching the current version (returns 412 Precondition Failed on mismatch)"`
	Body    struct {
		Title   *string `json:"title,omitempty" minLength:"1" maxLength:"120" example:"Updated Title" doc:"Optional new title; omit to keep existing title"`
		Body    *string `json:"body,omitempty" maxLength:"5000" example:"Updated body content." doc:"Optional new body; omit to keep existing body"`
		Version int32   `json:"version,omitempty" minimum:"1" example:"1" doc:"Optional fallback version when If-Match header is not sent (returns 409 Conflict on mismatch)"`
	}
}

type createNoteOutput struct {
	ETag     string `header:"ETag" example:"\"1\"" doc:"RFC 9110 strong entity-tag representing the current note version"`
	Location string `header:"Location" example:"/api/v1/notes/550e8400-e29b-41d4-a716-446655440000" doc:"RFC 9110 Location URI of the newly created note"`
	Body     Note
}

type noteOutput struct {
	ETag string `header:"ETag" example:"\"1\"" doc:"RFC 9110 strong entity-tag representing the current note version"`
	Body Note
}

type listNotesInput struct {
	Limit  int    `query:"limit" default:"20" minimum:"1" maximum:"100" doc:"Maximum number of notes to return per page (1-100)"`
	Cursor string `query:"cursor" doc:"Opaque next_cursor token returned by the previous page"`
}

type listNotesOutput struct {
	Link string `header:"Link" doc:"RFC 8288 Web Linking header with rel=\"next\" when more pages exist"`
	Body pagination.CursorPage[Note]
}

type noteIDInput struct {
	ID uuid.UUID `path:"id" format:"uuid" example:"550e8400-e29b-41d4-a716-446655440000" doc:"Note UUID"`
}

func (h *Handler) create(ctx context.Context, input *createNoteInput) (*createNoteOutput, error) {
	ownerID, err := requireOwnerID(ctx)
	if err != nil {
		return nil, err
	}

	created, err := h.service.Create(ctx, CreateInput{
		OwnerID: ownerID,
		Title:   input.Body.Title,
		Body:    input.Body.Body,
	})
	if err != nil {
		return nil, h.mapDomainError(err)
	}
	return &createNoteOutput{
		ETag:     formatStrongETag(created.Version),
		Location: "/api/v1/notes/" + created.ID.String(),
		Body:     created,
	}, nil
}

func (h *Handler) list(ctx context.Context, input *listNotesInput) (*listNotesOutput, error) {
	ownerID, err := requireOwnerID(ctx)
	if err != nil {
		return nil, err
	}

	page, err := h.service.List(ctx, ownerID, input.Limit, input.Cursor)
	if err != nil {
		return nil, h.mapDomainError(err)
	}
	var linkHeader string
	if page.HasMore && page.NextCursor != "" {
		linkHeader = fmt.Sprintf(`</api/v1/notes?limit=%d&cursor=%s>; rel="next"`, page.Limit, page.NextCursor)
	}
	return &listNotesOutput{
		Link: linkHeader,
		Body: page,
	}, nil
}

func (h *Handler) get(ctx context.Context, input *noteIDInput) (*noteOutput, error) {
	ownerID, err := requireOwnerID(ctx)
	if err != nil {
		return nil, err
	}

	n, err := h.service.Get(ctx, ownerID, input.ID)
	if err != nil {
		return nil, h.mapDomainError(err)
	}
	return &noteOutput{
		ETag: formatStrongETag(n.Version),
		Body: n,
	}, nil
}

func (h *Handler) update(ctx context.Context, input *updateNoteInput) (*noteOutput, error) {
	ownerID, err := requireOwnerID(ctx)
	if err != nil {
		return nil, err
	}

	usedIfMatch := strings.TrimSpace(input.IfMatch) != ""
	var (
		matchAny         bool
		expectedVersions []int32
	)
	if usedIfMatch {
		var parseErr error
		matchAny, expectedVersions, parseErr = parseIfMatchHeader(input.IfMatch)
		if parseErr != nil {
			return nil, huma.Error412PreconditionFailed(parseErr.Error())
		}
		if input.Body.Version > 0 && !matchAny && !slices.Contains(expectedVersions, input.Body.Version) {
			return nil, huma.Error400BadRequest("If-Match ETag does not match body version")
		}
	} else if input.Body.Version > 0 {
		expectedVersions = []int32{input.Body.Version}
	}

	if !matchAny && len(expectedVersions) == 0 {
		return nil, huma.Error428PreconditionRequired("If-Match header (or body version) is required for conditional updates")
	}

	updated, err := h.service.Update(ctx, UpdateInput{
		ID:               input.ID,
		OwnerID:          ownerID,
		Title:            input.Body.Title,
		Body:             input.Body.Body,
		MatchAnyVersion:  matchAny,
		ExpectedVersions: expectedVersions,
	})
	if err != nil {
		// Per RFC 9110 §13.1.1, a failed If-Match precondition returns 412 Precondition Failed.
		if usedIfMatch && errors.Is(err, ErrConflict) {
			return nil, huma.Error412PreconditionFailed("ETag in If-Match no longer matches current resource version")
		}
		return nil, h.mapDomainError(err)
	}
	return &noteOutput{
		ETag: formatStrongETag(updated.Version),
		Body: updated,
	}, nil
}

func (h *Handler) delete(ctx context.Context, input *noteIDInput) (*struct{}, error) {
	ownerID, err := requireOwnerID(ctx)
	if err != nil {
		return nil, err
	}

	if err := h.service.Delete(ctx, ownerID, input.ID); err != nil {
		return nil, h.mapDomainError(err)
	}
	return nil, nil
}

func requireOwnerID(ctx context.Context) (string, error) {
	principal, ok := auth.PrincipalFromContext(ctx)
	if !ok || strings.TrimSpace(principal.UserID) == "" {
		return "", huma.Error401Unauthorized("missing authenticated principal")
	}
	return principal.UserID, nil
}

func formatStrongETag(version int32) string {
	return fmt.Sprintf(`"%d"`, version)
}

// parseIfMatchHeader parses RFC 9110 §13.1.1 If-Match values:
//   - `*` matches any existing version (wildcard precondition)
//   - comma-separated strong ETags such as `"1"` or `"1", "2"`
//
// Weak ETags (`W/"1"`) are explicitly rejected per RFC 9110 §13.1.1.
func parseIfMatchHeader(raw string) (bool, []int32, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "*" {
		return true, nil, nil
	}

	parts := strings.Split(trimmed, ",")
	versions := make([]int32, 0, len(parts))
	for _, part := range parts {
		v := strings.TrimSpace(part)
		if v == "" {
			return false, nil, errors.New("empty ETag entry in If-Match header")
		}
		if strings.HasPrefix(v, "W/") || strings.HasPrefix(v, "w/") {
			return false, nil, errors.New("weak ETags are not allowed in If-Match per RFC 9110")
		}
		if len(v) < 2 || v[0] != '"' || v[len(v)-1] != '"' {
			return false, nil, errors.New(`If-Match must contain quoted strong ETags such as "1" or *`)
		}
		n, err := strconv.ParseInt(v[1:len(v)-1], 10, 32)
		if err != nil || n < 1 {
			return false, nil, errors.New("invalid ETag version in If-Match header")
		}
		versions = append(versions, int32(n))
	}
	return false, versions, nil
}

// mapDomainError is the single place translating domain sentinel errors into
// RFC 9457 HTTP errors while masking unexpected internal failures.
func (h *Handler) mapDomainError(err error) error {
	switch {
	case errors.Is(err, ErrNotFound):
		return huma.Error404NotFound(err.Error())
	case errors.Is(err, ErrInvalidTitle), errors.Is(err, ErrInvalidVersion), errors.Is(err, ErrEmptyUpdate):
		return huma.Error422UnprocessableEntity(err.Error())
	case errors.Is(err, ErrConflict):
		return huma.Error409Conflict(err.Error())
	case errors.Is(err, pagination.ErrInvalidCursor):
		return huma.Error400BadRequest(err.Error())
	default:
		return httpserver.InternalError(h.log, err)
	}
}
