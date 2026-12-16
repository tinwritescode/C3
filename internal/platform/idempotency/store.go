// Package idempotency implements IETF draft-ietf-httpapi-idempotency-key-header
// (and RFC 9651 quoted string) deduplication for POST mutations backed by either
// PostgreSQL (sqlc) or an in-memory store for tests.
package idempotency

import (
	"context"
	"maps"
	"sync"
	"time"
)

const (
	// HeaderName is the standard client-supplied idempotency key header.
	HeaderName = "Idempotency-Key"
	// ReplayedHeader is set to "true" when a cached response is replayed.
	ReplayedHeader = "Idempotency-Replayed"
	// DefaultTTL controls how long completed idempotency records are retained.
	DefaultTTL = 24 * time.Hour
	// MaxKeyLength bounds normalized client key length to protect storage & indexes.
	MaxKeyLength = 128
)

// Status tracks the lifecycle of an idempotency record.
type Status string

const (
	// StatusInProgress marks a request currently executing.
	StatusInProgress Status = "in_progress"
	// StatusCompleted marks a request whose response is cached for replay.
	StatusCompleted Status = "completed"
)

// Record stores an idempotent request lock and its cached HTTP response.
type Record struct {
	PrincipalID     string
	Key             string
	Method          string
	Path            string
	RequestHash     string
	Status          Status
	ResponseCode    int
	ResponseBody    []byte
	ContentType     string
	ResponseHeaders map[string]string
	ExpiresAt       time.Time
}

// ClaimResult reports whether the caller acquired execution ownership or found an existing record.
type ClaimResult struct {
	Acquired bool
	Existing *Record
}

// StoredResponse bundles the HTTP status, body, content type, and replayable headers
// persisted upon completion of an idempotent request.
type StoredResponse struct {
	StatusCode  int
	Body        []byte
	ContentType string
	Headers     map[string]string
}

// Store defines the persistence seam for idempotency keys.
type Store interface {
	Claim(ctx context.Context, rec Record) (ClaimResult, error)
	Complete(ctx context.Context, principalID, key string, resp StoredResponse) error
	Release(ctx context.Context, principalID, key string) error
}

// MemoryStore is a thread-safe in-memory Store adapter for fast unit tests.
type MemoryStore struct {
	mu    sync.Mutex
	items map[string]Record
	now   func() time.Time
}

// NewMemoryStore creates an initialized in-memory idempotency store.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		items: make(map[string]Record),
		now:   func() time.Time { return time.Now().UTC() },
	}
}

func compositeKey(principalID, key string) string {
	return principalID + "\x00" + key
}

// Claim atomically acquires an idempotency key or returns the existing live record.
func (s *MemoryStore) Claim(ctx context.Context, rec Record) (ClaimResult, error) {
	if err := ctx.Err(); err != nil {
		return ClaimResult{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	ck := compositeKey(rec.PrincipalID, rec.Key)
	if existing, ok := s.items[ck]; ok && existing.ExpiresAt.After(s.now()) {
		cp := existing
		cp.ResponseBody = append([]byte(nil), existing.ResponseBody...)
		if existing.ResponseHeaders != nil {
			cp.ResponseHeaders = maps.Clone(existing.ResponseHeaders)
		}
		return ClaimResult{Acquired: false, Existing: &cp}, nil
	}

	rec.Status = StatusInProgress
	s.items[ck] = rec
	return ClaimResult{Acquired: true}, nil
}

// Complete persists the final HTTP response and headers for subsequent replays.
func (s *MemoryStore) Complete(ctx context.Context, principalID, key string, resp StoredResponse) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	ck := compositeKey(principalID, key)
	rec, ok := s.items[ck]
	if !ok {
		return nil
	}
	rec.Status = StatusCompleted
	rec.ResponseCode = resp.StatusCode
	rec.ResponseBody = append([]byte(nil), resp.Body...)
	rec.ContentType = resp.ContentType
	if resp.Headers != nil {
		rec.ResponseHeaders = maps.Clone(resp.Headers)
	}
	s.items[ck] = rec
	return nil
}

// Release removes an in-progress key so transient 5xx failures can be retried.
func (s *MemoryStore) Release(ctx context.Context, principalID, key string) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	delete(s.items, compositeKey(principalID, key))
	return nil
}
