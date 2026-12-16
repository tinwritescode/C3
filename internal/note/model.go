// Package note implements a vertical feature slice demonstrating strict
// Layer Separation on top of battle-tested Go libraries:
//
//	handler.go             (Transport layer: Huma v2 + Echo v4, OpenAPI 3.1 + BearerAuth)
//	service.go             (Domain layer: business rules + google/uuid + zap, zero HTTP/SQL imports)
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
	ErrInvalidOwner   = errors.New("note owner is required")
	ErrInvalidTitle   = errors.New("note title must be between 1 and 120 characters")
	ErrEmptyUpdate    = errors.New("at least one of title or body must be provided")
	ErrInvalidVersion = errors.New("note version must be at least 1")
	ErrConflict       = errors.New("note was modified concurrently; refresh and retry")
)

// Note is the core domain entity.
type Note struct {
	ID        uuid.UUID `json:"id" example:"550e8400-e29b-41d4-a716-446655440000" doc:"Unique note UUID"`
	OwnerID   string    `json:"owner_id" example:"demo" doc:"Authenticated owner subject identifier"`
	Title     string    `json:"title" example:"Master Go SoC" doc:"Short title of the note"`
	Body      string    `json:"body" example:"Use battle-tested libraries behind clean seams." doc:"Optional markdown or plain-text body"`
	Version   int32     `json:"version" example:"1" doc:"Monotonic optimistic concurrency version"`
	CreatedAt time.Time `json:"created_at" example:"2026-12-15T14:00:00Z" doc:"UTC creation timestamp"`
	UpdatedAt time.Time `json:"updated_at" example:"2026-12-15T14:00:00Z" doc:"UTC last update timestamp"`
}

// CreateInput captures validated domain inputs for creating a Note.
type CreateInput struct {
	OwnerID string
	Title   string
	Body    string
}

// UpdateInput captures partial PATCH inputs with RFC 9110 optimistic concurrency control.
// Nil Title or Body preserves the existing stored value.
type UpdateInput struct {
	ID               uuid.UUID
	OwnerID          string
	Title            *string
	Body             *string
	MatchAnyVersion  bool
	ExpectedVersions []int32
}

// ListQuery specifies owner-scoped keyset pagination parameters passed to Repository.List.
// FetchLimit is typically limit+1 so Service can determine has_more without COUNT(*).
type ListQuery struct {
	OwnerID    string
	FetchLimit int
	After      *pagination.Cursor
}
