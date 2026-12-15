package note

import (
	"errors"
	"net/http"
	"strings"

	"github.com/tinwritescode/C3"
)

// Handler is the thin HTTP transport adapter for the note domain.
// It ONLY decodes requests, invokes Service, maps domain errors to HTTPError,
// and writes HTTP responses — zero business rules live here.
type Handler struct {
	service *Service
}

// NewHandler wires the HTTP transport layer to the domain service.
func NewHandler(service *Service) *Handler {
	return &Handler{service: service}
}

// RegisterRoutes mounts note endpoints onto a C3 route group.
func (h *Handler) RegisterRoutes(g *c3.Group) {
	g.GET("", h.list)
	g.POST("", h.create)
	g.GET("/:id", h.get)
	g.DELETE("/:id", h.delete)
}

type createNoteRequest struct {
	Title string `json:"title"`
	Body  string `json:"body"`
}

// Validate satisfies c3.Validatable so request validation runs automatically in c.Bind().
func (r createNoteRequest) Validate() error {
	if strings.TrimSpace(r.Title) == "" {
		return c3.ErrValidation("validation failed", map[string]string{
			"title": "title is required",
		})
	}
	return nil
}

func (h *Handler) create(c *c3.Context) error {
	var req createNoteRequest
	if err := c.Bind(&req); err != nil {
		return err
	}

	created, err := h.service.Create(c.Context(), CreateInput{
		Title: req.Title,
		Body:  req.Body,
	})
	if err != nil {
		return mapDomainError(err)
	}
	return c.JSON(http.StatusCreated, created)
}

func (h *Handler) list(c *c3.Context) error {
	notes, err := h.service.List(c.Context())
	if err != nil {
		return mapDomainError(err)
	}
	return c.JSON(http.StatusOK, map[string]any{"items": notes})
}

func (h *Handler) get(c *c3.Context) error {
	n, err := h.service.Get(c.Context(), c.Param("id"))
	if err != nil {
		return mapDomainError(err)
	}
	return c.JSON(http.StatusOK, n)
}

func (h *Handler) delete(c *c3.Context) error {
	if err := h.service.Delete(c.Context(), c.Param("id")); err != nil {
		return mapDomainError(err)
	}
	return c.NoContent()
}

// mapDomainError is the single place translating domain sentinel errors into
// HTTP errors (DRY + clean transport/domain separation).
func mapDomainError(err error) error {
	switch {
	case errors.Is(err, ErrNotFound):
		return c3.ErrNotFound(err.Error())
	case errors.Is(err, ErrInvalidTitle):
		return c3.ErrValidation(err.Error(), nil)
	default:
		return err
	}
}
