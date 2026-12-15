package note

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	"go.uber.org/zap"

	"github.com/tinwritescode/C3/internal/platform/httpserver"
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
		Summary:     "List notes",
		Description: "Returns all notes ordered by creation time.",
		Tags:        []string{"Notes"},
	}, h.list)

	huma.Register(group, huma.Operation{
		OperationID:   "create-note",
		Method:        http.MethodPost,
		Path:          "",
		Summary:       "Create a note",
		Description:   "Validates and stores a new note.",
		Tags:          []string{"Notes"},
		DefaultStatus: http.StatusCreated,
	}, h.create)

	huma.Register(group, huma.Operation{
		OperationID: "get-note",
		Method:      http.MethodGet,
		Path:        "/{id}",
		Summary:     "Get a note by ID",
		Description: "Fetches a single note by its UUID.",
		Tags:        []string{"Notes"},
	}, h.get)

	huma.Register(group, huma.Operation{
		OperationID:   "delete-note",
		Method:        http.MethodDelete,
		Path:          "/{id}",
		Summary:       "Delete a note",
		Description:   "Deletes an existing note by its UUID.",
		Tags:          []string{"Notes"},
		DefaultStatus: http.StatusNoContent,
	}, h.delete)
}

type createNoteInput struct {
	Body struct {
		Title string `json:"title" minLength:"1" maxLength:"120" required:"true" example:"Master Go SoC" doc:"Short title of the note"`
		Body  string `json:"body,omitempty" maxLength:"5000" example:"Use battle-tested libraries behind clean seams." doc:"Optional markdown or text body"`
	}
}

type noteOutput struct {
	Body Note
}

type listNotesOutput struct {
	Body struct {
		Items []Note `json:"items" doc:"List of notes"`
	}
}

type noteIDInput struct {
	ID string `path:"id" format:"uuid" example:"550e8400-e29b-41d4-a716-446655440000" doc:"Note UUID"`
}

func (h *Handler) create(ctx context.Context, input *createNoteInput) (*noteOutput, error) {
	created, err := h.service.Create(ctx, CreateInput{
		Title: input.Body.Title,
		Body:  input.Body.Body,
	})
	if err != nil {
		return nil, h.mapDomainError(err)
	}
	return &noteOutput{Body: created}, nil
}

func (h *Handler) list(ctx context.Context, _ *struct{}) (*listNotesOutput, error) {
	notes, err := h.service.List(ctx)
	if err != nil {
		return nil, h.mapDomainError(err)
	}
	resp := &listNotesOutput{}
	resp.Body.Items = notes
	return resp, nil
}

func (h *Handler) get(ctx context.Context, input *noteIDInput) (*noteOutput, error) {
	id, err := uuid.Parse(input.ID)
	if err != nil {
		return nil, huma.Error400BadRequest("id must be a valid UUID")
	}

	n, err := h.service.Get(ctx, id)
	if err != nil {
		return nil, h.mapDomainError(err)
	}
	return &noteOutput{Body: n}, nil
}

func (h *Handler) delete(ctx context.Context, input *noteIDInput) (*struct{}, error) {
	id, err := uuid.Parse(input.ID)
	if err != nil {
		return nil, huma.Error400BadRequest("id must be a valid UUID")
	}

	if err := h.service.Delete(ctx, id); err != nil {
		return nil, h.mapDomainError(err)
	}
	return nil, nil
}

// mapDomainError is the single place translating domain sentinel errors into
// RFC 9457 HTTP errors while masking unexpected internal failures.
func (h *Handler) mapDomainError(err error) error {
	switch {
	case errors.Is(err, ErrNotFound):
		return huma.Error404NotFound(err.Error())
	case errors.Is(err, ErrInvalidTitle):
		return huma.Error422UnprocessableEntity(err.Error())
	default:
		return httpserver.InternalError(h.log, err)
	}
}
