package note

import (
	"context"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/google/uuid"
)

// Repository defines the owner-scoped persistence seam owned by the note domain.
// Swap MemoryRepository for PostgresRepository without editing Service or Handler.
type Repository interface {
	Create(ctx context.Context, n Note) error
	GetByID(ctx context.Context, ownerID string, id uuid.UUID) (Note, error)
	List(ctx context.Context, query ListQuery) ([]Note, error)
	Update(ctx context.Context, input UpdateInput, updatedAt time.Time) (Note, error)
	Delete(ctx context.Context, ownerID string, id uuid.UUID) error
}

// MemoryRepository is a thread-safe in-memory adapter for Repository.
type MemoryRepository struct {
	mu    sync.RWMutex
	items map[uuid.UUID]Note
}

// NewMemoryRepository returns an initialized in-memory store.
func NewMemoryRepository() *MemoryRepository {
	return &MemoryRepository{
		items: make(map[uuid.UUID]Note),
	}
}

// Create stores a note in memory.
func (r *MemoryRepository) Create(ctx context.Context, n Note) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	r.items[n.ID] = n
	return nil
}

// GetByID returns a note owned by ownerID, or ErrNotFound.
func (r *MemoryRepository) GetByID(ctx context.Context, ownerID string, id uuid.UUID) (Note, error) {
	if err := ctx.Err(); err != nil {
		return Note{}, err
	}
	r.mu.RLock()
	defer r.mu.RUnlock()

	n, ok := r.items[id]
	if !ok || n.OwnerID != ownerID {
		return Note{}, ErrNotFound
	}
	return n, nil
}

// List returns notes owned by query.OwnerID ordered by (created_at, id).
func (r *MemoryRepository) List(ctx context.Context, query ListQuery) ([]Note, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	r.mu.RLock()
	defer r.mu.RUnlock()

	all := make([]Note, 0, len(r.items))
	for _, n := range r.items {
		if n.OwnerID != query.OwnerID {
			continue
		}
		if query.After != nil {
			if n.CreatedAt.Before(query.After.CreatedAt) {
				continue
			}
			if n.CreatedAt.Equal(query.After.CreatedAt) && n.ID.String() <= query.After.ID.String() {
				continue
			}
		}
		all = append(all, n)
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].CreatedAt.Equal(all[j].CreatedAt) {
			return all[i].ID.String() < all[j].ID.String()
		}
		return all[i].CreatedAt.Before(all[j].CreatedAt)
	})

	if query.FetchLimit > 0 && len(all) > query.FetchLimit {
		all = all[:query.FetchLimit]
	}
	return all, nil
}

// Update applies a partial, optimistic-locked update scoped to input.OwnerID.
func (r *MemoryRepository) Update(ctx context.Context, input UpdateInput, updatedAt time.Time) (Note, error) {
	if err := ctx.Err(); err != nil {
		return Note{}, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	existing, ok := r.items[input.ID]
	if !ok || existing.OwnerID != input.OwnerID {
		return Note{}, ErrNotFound
	}
	if !input.MatchAnyVersion && !slices.Contains(input.ExpectedVersions, existing.Version) {
		return Note{}, ErrConflict
	}

	if input.Title != nil {
		existing.Title = *input.Title
	}
	if input.Body != nil {
		existing.Body = *input.Body
	}
	existing.Version++
	existing.UpdatedAt = updatedAt
	r.items[input.ID] = existing
	return existing, nil
}

// Delete removes a note owned by ownerID or returns ErrNotFound.
func (r *MemoryRepository) Delete(ctx context.Context, ownerID string, id uuid.UUID) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	n, ok := r.items[id]
	if !ok || n.OwnerID != ownerID {
		return ErrNotFound
	}
	delete(r.items, id)
	return nil
}
