// Package note implements a vertical feature slice demonstrating strict
// Layer Separation on top of the C3 web framework:
//
//	handler.go     (Transport layer: HTTP/JSON <-> Service calls)
//	service.go     (Domain/Use-case layer: business rules, zero HTTP imports)
//	repository.go  (Persistence seam + in-memory adapter)
//	model.go       (Pure domain entities and domain errors)
package note

import (
	"errors"
	"time"
)

// Domain sentinel errors — transport-agnostic so any adapter (HTTP, gRPC, CLI)
// can map them to its own protocol status codes.
var (
	ErrNotFound     = errors.New("note not found")
	ErrInvalidTitle = errors.New("note title must be between 1 and 120 characters")
)

// Note is the core domain entity.
type Note struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	Body      string    `json:"body"`
	CreatedAt time.Time `json:"created_at"`
}

// CreateInput captures domain inputs for creating a Note.
type CreateInput struct {
	Title string
	Body  string
}
