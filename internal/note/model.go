// Package note implements a vertical feature slice demonstrating strict
// Layer Separation on top of battle-tested Go libraries:
//
//	handler.go             (Transport layer: Huma v2 + Echo v4, OpenAPI 3.1 + BearerAuth)
//	service.go             (Domain layer: business rules + google/uuid + zap, zero HTTP imports)
//	repository.go          (Persistence seam + in-memory adapter for fast unit tests)
//	postgres_repository.go (PostgreSQL adapter backed by sqlc + pgx/v5)
//	model.go               (Pure domain entities and domain errors)
package note

import (
	"errors"
	"time"

	"github.com/google/uuid"

	"github.com/tinwritescode/C3/internal/platform/pagination"
)

// Domain sentinel errors — transport-agnostic so HTTP, gRPC, or CLI adapters
// each map them to their own protocol error codes.
var (
	ErrNotFound       = errors.New("note not found")
	ErrInvalidTitle   = errors.New("note title must be between 1 and 120 characters")
	ErrInvalidVersion = errors.New("note version must be at least 1")
	ErrConflict       = errors.New("note was modified concurrently; refresh and retry")
)

// Note is the core domain entity.
type Note struct {
	ID        uuid.UUID `json:"id"`
	Title     string    `json:"title"`
	Body      string    `json:"body"`
	Version   int32     `json:"version"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// CreateInput captures validated domain inputs for creating a Note.
type CreateInput struct {
	Title string
	Body  string
}

// UpdateInput captures validated domain inputs for optimistically updating a Note.
type UpdateInput struct {
	ID      uuid.UUID
	Title   string
	Body    string
	Version int32
}

// ListQuery specifies keyset pagination parameters passed to Repository.List.
// FetchLimit is typically limit+1 so Service can determine has_more without COUNT(*).
type ListQuery struct {
	FetchLimit int
	After      *pagination.Cursor
}
