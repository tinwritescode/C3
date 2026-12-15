// Package pagination provides reusable, transport-agnostic generic response
// envelopes and opaque cursor encoding for Cursor (Keyset) and Offset pagination.
//
// Standard in C3:
//   - CursorPage[T] is the default for list endpoints (O(1) index seek, zero drift).
//   - OffsetPage[T] is provided for small, bounded admin tables that require page numbers.
package pagination

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
)

const (
	// DefaultLimit is applied whenever a caller omits or passes a non-positive limit.
	DefaultLimit = 20
	// MaxLimit caps page sizes to protect database latency and memory.
	MaxLimit = 100
)

// ErrInvalidCursor is returned when a client supplies a malformed or corrupted cursor token.
var ErrInvalidCursor = errors.New("invalid pagination cursor")

// Cursor represents a deterministic composite keyset position (created_at, id).
// Serialized as an opaque base64url string so clients never couple to internal columns.
type Cursor struct {
	CreatedAt time.Time `json:"c"`
	ID        uuid.UUID `json:"i"`
}

// ClampLimit normalizes a requested page size into [1, MaxLimit], defaulting to DefaultLimit.
func ClampLimit(limit int) int {
	if limit <= 0 {
		return DefaultLimit
	}
	if limit > MaxLimit {
		return MaxLimit
	}
	return limit
}

// EncodeCursor serializes a (created_at, id) keyset position into an opaque URL-safe cursor.
func EncodeCursor(createdAt time.Time, id uuid.UUID) string {
	raw, err := json.Marshal(Cursor{
		CreatedAt: createdAt.UTC(),
		ID:        id,
	})
	if err != nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(raw)
}

// DecodeCursor parses an opaque base64url cursor back into a validated Cursor.
func DecodeCursor(encoded string) (Cursor, error) {
	decoded, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return Cursor{}, fmt.Errorf("%w: invalid base64", ErrInvalidCursor)
	}

	var cur Cursor
	if err := json.Unmarshal(decoded, &cur); err != nil {
		return Cursor{}, fmt.Errorf("%w: invalid payload", ErrInvalidCursor)
	}
	if cur.CreatedAt.IsZero() || cur.ID == uuid.Nil {
		return Cursor{}, fmt.Errorf("%w: missing keyset fields", ErrInvalidCursor)
	}
	cur.CreatedAt = cur.CreatedAt.UTC()
	return cur, nil
}

// CursorPage is the standard keyset pagination envelope used across C3 list APIs.
type CursorPage[T any] struct {
	Items      []T    `json:"items" doc:"Items in the current page"`
	NextCursor string `json:"next_cursor,omitempty" example:"eyJjIjoiMjAyNi0xMi0xNVQxNDowMDowMFoiLCJpIjoiNTUwZTg0MDAtZTI5Yi00MWQ0LWE3MTYtNDQ2NjU1NDQwMDAwIn0" doc:"Opaque cursor to pass as ?cursor=... to fetch the next page"`
	HasMore    bool   `json:"has_more" doc:"True when at least one additional page exists"`
	Limit      int    `json:"limit" example:"20" doc:"Effective page size applied to this request"`
}

// NewCursorPage applies the N+1 pagination pattern once (DRY):
// Pass items queried with `LIMIT limit+1`. When len(items) > limit, the extra
// sentinel row is trimmed, HasMore is set to true, and NextCursor is encoded
// from the last returned item.
func NewCursorPage[T any](items []T, limit int, encode func(T) string) CursorPage[T] {
	limit = ClampLimit(limit)
	if items == nil {
		items = make([]T, 0)
	}

	hasMore := len(items) > limit
	if hasMore {
		items = items[:limit]
	}

	var nextCursor string
	if hasMore && len(items) > 0 && encode != nil {
		nextCursor = encode(items[len(items)-1])
	}

	return CursorPage[T]{
		Items:      items,
		NextCursor: nextCursor,
		HasMore:    hasMore,
		Limit:      limit,
	}
}

// OffsetPage is the standard offset/page-number envelope reserved for small,
// bounded admin tables where jumping to arbitrary page numbers is required.
type OffsetPage[T any] struct {
	Items      []T   `json:"items" doc:"Items in the current page"`
	Page       int   `json:"page" example:"1" doc:"1-based current page number"`
	Limit      int   `json:"limit" example:"20" doc:"Maximum items per page"`
	TotalItems int64 `json:"total_items" example:"42" doc:"Total matching items across all pages"`
	TotalPages int   `json:"total_pages" example:"3" doc:"Total number of pages"`
	HasMore    bool  `json:"has_more" doc:"True when page < total_pages"`
}

// NewOffsetPage builds a consistent OffsetPage envelope from a page slice and total count.
func NewOffsetPage[T any](items []T, page, limit int, totalItems int64) OffsetPage[T] {
	if page < 1 {
		page = 1
	}
	limit = ClampLimit(limit)
	if items == nil {
		items = make([]T, 0)
	}
	if totalItems < 0 {
		totalItems = 0
	}

	totalPages := 0
	if totalItems > 0 {
		totalPages = int((totalItems + int64(limit) - 1) / int64(limit))
	}

	return OffsetPage[T]{
		Items:      items,
		Page:       page,
		Limit:      limit,
		TotalItems: totalItems,
		TotalPages: totalPages,
		HasMore:    page < totalPages,
	}
}
