package note

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"github.com/tinwritescode/C3/internal/platform/pagination"
)

// Service owns note business rules and orchestrates persistence.
// Notice: ZERO Echo or net/http imports — completely transport-agnostic.
type Service struct {
	repo Repository
	log  *zap.Logger
	now  func() time.Time
}

// NewService explicitly injects dependencies (no package-level globals).
func NewService(repo Repository, log *zap.Logger) *Service {
	if log == nil {
		log = zap.NewNop()
	}
	return &Service{
		repo: repo,
		log:  log,
		now:  func() time.Time { return time.Now().UTC() },
	}
}

// Create validates input, assigns a UUID, and persists a new note.
func (s *Service) Create(ctx context.Context, input CreateInput) (Note, error) {
	title := strings.TrimSpace(input.Title)
	if len(title) == 0 || len(title) > 120 {
		return Note{}, ErrInvalidTitle
	}

	now := s.now()
	n := Note{
		ID:        uuid.New(),
		Title:     title,
		Body:      strings.TrimSpace(input.Body),
		Version:   1,
		CreatedAt: now,
		UpdatedAt: now,
	}

	if err := s.repo.Create(ctx, n); err != nil {
		return Note{}, err
	}

	s.log.Info("note created", zap.String("note_id", n.ID.String()))
	return n, nil
}

// Get fetches a note by its UUID.
func (s *Service) Get(ctx context.Context, id uuid.UUID) (Note, error) {
	return s.repo.GetByID(ctx, id)
}

// List returns a cursor-paginated page of notes using the N+1 keyset strategy
// (no COUNT(*), O(1) index seek, zero drift when new notes arrive).
func (s *Service) List(ctx context.Context, limit int, rawCursor string) (pagination.CursorPage[Note], error) {
	clamped := pagination.ClampLimit(limit)

	var after *pagination.Cursor
	if rawCursor != "" {
		decoded, err := pagination.DecodeCursor(rawCursor)
		if err != nil {
			return pagination.CursorPage[Note]{}, err
		}
		after = &decoded
	}

	rows, err := s.repo.List(ctx, ListQuery{
		FetchLimit: clamped + 1,
		After:      after,
	})
	if err != nil {
		return pagination.CursorPage[Note]{}, err
	}

	return pagination.NewCursorPage(rows, clamped, func(n Note) string {
		return pagination.EncodeCursor(n.CreatedAt, n.ID)
	}), nil
}

// Update validates input and performs an optimistic-locked update requiring a matching version.
func (s *Service) Update(ctx context.Context, input UpdateInput) (Note, error) {
	title := strings.TrimSpace(input.Title)
	if len(title) == 0 || len(title) > 120 {
		return Note{}, ErrInvalidTitle
	}
	if input.Version < 1 {
		return Note{}, ErrInvalidVersion
	}

	updated, err := s.repo.Update(ctx, UpdateInput{
		ID:      input.ID,
		Title:   title,
		Body:    strings.TrimSpace(input.Body),
		Version: input.Version,
	}, s.now())
	if err != nil {
		return Note{}, err
	}

	s.log.Info("note updated",
		zap.String("note_id", updated.ID.String()),
		zap.Int32("version", updated.Version),
	)
	return updated, nil
}

// Delete removes a note by its UUID.
func (s *Service) Delete(ctx context.Context, id uuid.UUID) error {
	if err := s.repo.Delete(ctx, id); err != nil {
		return err
	}
	s.log.Info("note deleted", zap.String("note_id", id.String()))
	return nil
}
