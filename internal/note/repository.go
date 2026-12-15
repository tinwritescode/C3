package note

import (
	"context"
	"sort"
	"sync"
	"time"

	"github.com/google/uuid"
)

// Repository defines the persistence seam owned by the note domain.
// Swap MemoryRepository for a PostgreSQL adapter (e.g., pgx/sqlc or GORM)
// without editing a single line of Service or Handler.
type Repository interface {
	Create(ctx context.Context, n Note) error
	GetByID(ctx context.Context, id uuid.UUID) (Note, error)
	List(ctx context.Context, query ListQuery) ([]Note, error)
	Update(ctx context.Context, input UpdateInput, updatedAt time.Time) (Note, error)
	Delete(ctx context.Context, id uuid.UUID) error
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

// GetByID returns a note by UUID or ErrNotFound.
func (r *MemoryRepository) GetByID(ctx context.Context, id uuid.UUID) (Note, error) {
	if err := ctx.Err(); err != nil {
		return Note{}, err
	}
	r.mu.RLock()
	defer r.mu.RUnlock()

	n, ok := r.items[id]
	if !ok {
		return Note{}, ErrNotFound
	}
	return n, nil
}

// List returns notes ordered by (created_at, id) matching the keyset cursor and fetch limit.
func (r *MemoryRepository) List(ctx context.Context, query ListQuery) ([]Note, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	r.mu.RLock()
	defer r.mu.RUnlock()

	all := make([]Note, 0, len(r.items))
	for _, n := range r.items {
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

// Update applies an optimistic-locked update, returning ErrConflict on stale version.
func (r *MemoryRepository) Update(ctx context.Context, input UpdateInput, updatedAt time.Time) (Note, error) {
	if err := ctx.Err(); err != nil {
		return Note{}, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	existing, ok := r.items[input.ID]
	if !ok {
		return Note{}, ErrNotFound
	}
	if existing.Version != input.Version {
		return Note{}, ErrConflict
	}

	existing.Title = input.Title
	existing.Body = input.Body
	existing.Version++
	existing.UpdatedAt = updatedAt
	r.items[input.ID] = existing
	return existing, nil
}

// Delete removes a note by UUID or returns ErrNotFound.
func (r *MemoryRepository) Delete(ctx context.Context, id uuid.UUID) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	if _, ok := r.items[id]; !ok {
		return ErrNotFound
	}
	delete(r.items, id)
	return nil
}
