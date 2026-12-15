package note

import (
	"errors"
	"net/http"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"

	"github.com/tinwritescode/C3/internal/platform/httpserver"
)

// Handler is the thin Echo v4 transport adapter for the note domain.
// It ONLY binds/validates DTOs, delegates to Service, maps domain errors,
// and returns JSON responses — zero business logic lives here.
type Handler struct {
	service *Service
}

// NewHandler wires the HTTP transport layer to the domain service.
func NewHandler(service *Service) *Handler {
	return &Handler{service: service}
}

// RegisterRoutes mounts note endpoints onto an Echo route group.
func (h *Handler) RegisterRoutes(g *echo.Group) {
	g.GET("", h.list)
	g.POST("", h.create)
	g.GET("/:id", h.get)
	g.DELETE("/:id", h.delete)
}

// createNoteRequest uses declarative go-playground/validator struct tags
// instead of manual if-checks in every handler (DRY).
type createNoteRequest struct {
	Title string `json:"title" validate:"required,min=1,max=120"`
	Body  string `json:"body" validate:"max=5000"`
}

func (h *Handler) create(c echo.Context) error {
	req, err := httpserver.BindAndValidate[createNoteRequest](c)
	if err != nil {
		return err
	}

	created, err := h.service.Create(c.Request().Context(), CreateInput{
		Title: req.Title,
		Body:  req.Body,
	})
	if err != nil {
		return mapDomainError(err)
	}
	return c.JSON(http.StatusCreated, created)
}

func (h *Handler) list(c echo.Context) error {
	notes, err := h.service.List(c.Request().Context())
	if err != nil {
		return mapDomainError(err)
	}
	return c.JSON(http.StatusOK, map[string]any{"items": notes})
}

func (h *Handler) get(c echo.Context) error {
	id, err := parseNoteID(c)
	if err != nil {
		return err
	}

	n, err := h.service.Get(c.Request().Context(), id)
	if err != nil {
		return mapDomainError(err)
	}
	return c.JSON(http.StatusOK, n)
}

func (h *Handler) delete(c echo.Context) error {
	id, err := parseNoteID(c)
	if err != nil {
		return err
	}

	if err := h.service.Delete(c.Request().Context(), id); err != nil {
		return mapDomainError(err)
	}
	return c.NoContent(http.StatusNoContent)
}

func parseNoteID(c echo.Context) (uuid.UUID, error) {
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		return uuid.Nil, httpserver.NewAPIError(http.StatusBadRequest, "invalid_id", "id must be a valid UUID")
	}
	return id, nil
}

// mapDomainError is the single place translating domain sentinel errors into
// HTTP errors (DRY + clean transport/domain separation).
func mapDomainError(err error) error {
	switch {
	case errors.Is(err, ErrNotFound):
		return httpserver.NewAPIError(http.StatusNotFound, "not_found", err.Error())
	case errors.Is(err, ErrInvalidTitle):
		return httpserver.NewAPIError(http.StatusUnprocessableEntity, "validation_failed", err.Error())
	default:
		return err
	}
}
