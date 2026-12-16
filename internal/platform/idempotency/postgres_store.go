package idempotency

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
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
// If a concurrent in-flight key is released between INSERT and SELECT, Claim retries once
// instead of surfacing a spurious pgx.ErrNoRows 500 error.
func (s *PostgresStore) Claim(ctx context.Context, rec Record) (ClaimResult, error) {
	for attempt := range 2 {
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
			if errors.Is(err, pgx.ErrNoRows) && attempt == 0 {
				// Conflicting in-flight record was released concurrently; retry acquiring.
				continue
			}
			return ClaimResult{}, fmt.Errorf("fetch existing idempotency key: %w", err)
		}

		var headers map[string]string
		if len(existing.ResponseHeaders) > 0 {
			if err := json.Unmarshal(existing.ResponseHeaders, &headers); err != nil {
				return ClaimResult{}, fmt.Errorf("unmarshal idempotency headers: %w", err)
			}
		}

		return ClaimResult{
			Acquired: false,
			Existing: &Record{
				PrincipalID:     existing.PrincipalID,
				Key:             existing.Key,
				Method:          existing.Method,
				Path:            existing.Path,
				RequestHash:     existing.RequestHash,
				Status:          Status(existing.Status),
				ResponseCode:    int(existing.ResponseCode),
				ResponseBody:    existing.ResponseBody,
				ContentType:     existing.ContentType,
				ResponseHeaders: headers,
				ExpiresAt:       existing.ExpiresAt,
			},
		}, nil
	}

	return ClaimResult{}, errors.New("failed to acquire idempotency key after concurrent release")
}

// Complete stores the final HTTP status, content type, headers, and payload for replay.
func (s *PostgresStore) Complete(ctx context.Context, principalID, key string, resp StoredResponse) error {
	rawHeaders := []byte("{}")
	if len(resp.Headers) > 0 {
		encoded, err := json.Marshal(resp.Headers)
		if err != nil {
			return fmt.Errorf("marshal idempotency headers: %w", err)
		}
		rawHeaders = encoded
	}

	if err := s.queries.CompleteIdempotencyKey(ctx, idemsql.CompleteIdempotencyKeyParams{
		PrincipalID:     principalID,
		Key:             key,
		ResponseCode:    int32(resp.StatusCode),
		ResponseBody:    resp.Body,
		ContentType:     resp.ContentType,
		ResponseHeaders: rawHeaders,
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
