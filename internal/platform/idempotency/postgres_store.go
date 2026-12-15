package idempotency

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tinwritescode/C3/internal/platform/idempotency/idemsql"
)

var _ Store = (*PostgresStore)(nil)

// PostgresStore persists idempotency keys in PostgreSQL using sqlc-generated queries.
// Atomic INSERT ... ON CONFLICT DO NOTHING guarantees only one replica executes
// a retried request even under high concurrency.
type PostgresStore struct {
	queries *idemsql.Queries
	now     func() time.Time
}

// NewPostgresStore constructs a PostgreSQL-backed idempotency store.
func NewPostgresStore(pool *pgxpool.Pool) *PostgresStore {
	return &PostgresStore{
		queries: idemsql.New(pool),
		now:     func() time.Time { return time.Now().UTC() },
	}
}

// Claim atomically inserts a new in-progress idempotency key or returns the existing record.
func (s *PostgresStore) Claim(ctx context.Context, rec Record) (ClaimResult, error) {
	if err := s.queries.DeleteExpiredIdempotencyKey(ctx, idemsql.DeleteExpiredIdempotencyKeyParams{
		PrincipalID: rec.PrincipalID,
		Key:         rec.Key,
		ExpiresAt:   s.now(),
	}); err != nil {
		return ClaimResult{}, fmt.Errorf("prune expired idempotency key: %w", err)
	}

	affected, err := s.queries.InsertIdempotencyKey(ctx, idemsql.InsertIdempotencyKeyParams{
		PrincipalID: rec.PrincipalID,
		Key:         rec.Key,
		Method:      rec.Method,
		Path:        rec.Path,
		RequestHash: rec.RequestHash,
		ExpiresAt:   rec.ExpiresAt,
	})
	if err != nil {
		return ClaimResult{}, fmt.Errorf("claim idempotency key: %w", err)
	}
	if affected == 1 {
		return ClaimResult{Acquired: true}, nil
	}

	existing, err := s.queries.GetIdempotencyKey(ctx, idemsql.GetIdempotencyKeyParams{
		PrincipalID: rec.PrincipalID,
		Key:         rec.Key,
	})
	if err != nil {
		return ClaimResult{}, fmt.Errorf("fetch existing idempotency key: %w", err)
	}

	return ClaimResult{
		Acquired: false,
		Existing: &Record{
			PrincipalID:  existing.PrincipalID,
			Key:          existing.Key,
			Method:       existing.Method,
			Path:         existing.Path,
			RequestHash:  existing.RequestHash,
			Status:       Status(existing.Status),
			ResponseCode: int(existing.ResponseCode),
			ResponseBody: existing.ResponseBody,
			ContentType:  existing.ContentType,
			ExpiresAt:    existing.ExpiresAt,
		},
	}, nil
}

// Complete stores the final HTTP status, content type, and payload for replay.
func (s *PostgresStore) Complete(ctx context.Context, principalID, key string, statusCode int, body []byte, contentType string) error {
	if err := s.queries.CompleteIdempotencyKey(ctx, idemsql.CompleteIdempotencyKeyParams{
		PrincipalID:  principalID,
		Key:          key,
		ResponseCode: int32(statusCode),
		ResponseBody: body,
		ContentType:  contentType,
	}); err != nil {
		return fmt.Errorf("complete idempotency key: %w", err)
	}
	return nil
}

// Release deletes an in-progress record when execution fails with a 5xx error.
func (s *PostgresStore) Release(ctx context.Context, principalID, key string) error {
	if err := s.queries.DeleteIdempotencyKey(ctx, idemsql.DeleteIdempotencyKeyParams{
		PrincipalID: principalID,
		Key:         key,
	}); err != nil {
		return fmt.Errorf("release idempotency key: %w", err)
	}
	return nil
}
