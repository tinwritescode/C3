package note

import (
	"context"
	"sort"
	"sync"

	"github.com/google/uuid"
)

// Repository defines the persistence seam owned by the note domain.
// Swap MemoryRepository for a PostgreSQL adapter (e.g., pgx/sqlc or GORM)
// without editing a single line of Service or Handler.
type Repository interface {
	Create(ctx context.Context, n Note) error
	GetByID(ctx context.Context, id uuid.UUID) (Note, error)
	List(ctx context.Context) ([]Note, error)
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

// List returns all notes ordered by creation time.
func (r *MemoryRepository) List(ctx context.Context) ([]Note, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	r.mu.RLock()
	defer r.mu.RUnlock()

	out := make([]Note, 0, len(r.items))
	for _, n := range r.items {
		out = append(out, n)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].ID.String() < out[j].ID.String()
		}
		return out[i].CreatedAt.Before(out[j].CreatedAt)
	})
	return out, nil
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
