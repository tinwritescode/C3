package note

import (
	"context"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"github.com/tinwritescode/C3/internal/platform/pagination"
)

// Service owns note business rules and orchestrates persistence.
// Notice: ZERO Echo, Huma, net/http, JWT, or pgx imports — completely transport-agnostic.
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

// Create validates input, assigns a UUID, and persists a new note owned by input.OwnerID.
func (s *Service) Create(ctx context.Context, input CreateInput) (Note, error) {
	ownerID, err := validateOwnerID(input.OwnerID)
	if err != nil {
		return Note{}, err
	}
	title, err := validateTitle(input.Title)
	if err != nil {
		return Note{}, err
	}

	now := s.now()
	n := Note{
		ID:        uuid.New(),
		OwnerID:   ownerID,
		Title:     title,
		Body:      strings.TrimSpace(input.Body),
		Version:   1,
		CreatedAt: now,
		UpdatedAt: now,
	}

	if err := s.repo.Create(ctx, n); err != nil {
		return Note{}, err
	}

	s.log.Info("note created",
		zap.String("note_id", n.ID.String()),
		zap.String("owner_id", n.OwnerID),
	)
	return n, nil
}

// Get fetches a note owned by ownerID.
func (s *Service) Get(ctx context.Context, ownerID string, id uuid.UUID) (Note, error) {
	ownerID, err := validateOwnerID(ownerID)
	if err != nil {
		return Note{}, err
	}
	return s.repo.GetByID(ctx, ownerID, id)
}

// List returns an owner-scoped, cursor-paginated page of notes using the N+1 keyset strategy
// (no COUNT(*), O(1) index seek, zero drift when new notes arrive).
func (s *Service) List(ctx context.Context, ownerID string, limit int, rawCursor string) (pagination.CursorPage[Note], error) {
	ownerID, err := validateOwnerID(ownerID)
	if err != nil {
		return pagination.CursorPage[Note]{}, err
	}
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
		OwnerID:    ownerID,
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

// Update validates partial PATCH inputs and performs an optimistic-locked update scoped to owner_id.
func (s *Service) Update(ctx context.Context, input UpdateInput) (Note, error) {
	ownerID, err := validateOwnerID(input.OwnerID)
	if err != nil {
		return Note{}, err
	}
	if input.Title == nil && input.Body == nil {
		return Note{}, ErrEmptyUpdate
	}

	normalized := UpdateInput{
		ID:               input.ID,
		OwnerID:          ownerID,
		MatchAnyVersion:  input.MatchAnyVersion,
		ExpectedVersions: input.ExpectedVersions,
	}
	if input.Title != nil {
		title, err := validateTitle(*input.Title)
		if err != nil {
			return Note{}, err
		}
		normalized.Title = &title
	}
	if input.Body != nil {
		body := strings.TrimSpace(*input.Body)
		normalized.Body = &body
	}
	if !normalized.MatchAnyVersion {
		if len(normalized.ExpectedVersions) == 0 {
			return Note{}, ErrInvalidVersion
		}
		for _, v := range normalized.ExpectedVersions {
			if v < 1 {
				return Note{}, ErrInvalidVersion
			}
		}
	}

	updated, err := s.repo.Update(ctx, normalized, s.now())
	if err != nil {
		return Note{}, err
	}

	s.log.Info("note updated",
		zap.String("note_id", updated.ID.String()),
		zap.String("owner_id", updated.OwnerID),
		zap.Int32("version", updated.Version),
	)
	return updated, nil
}

// Delete removes a note owned by ownerID.
func (s *Service) Delete(ctx context.Context, ownerID string, id uuid.UUID) error {
	ownerID, err := validateOwnerID(ownerID)
	if err != nil {
		return err
	}
	if err := s.repo.Delete(ctx, ownerID, id); err != nil {
		return err
	}
	s.log.Info("note deleted",
		zap.String("note_id", id.String()),
		zap.String("owner_id", ownerID),
	)
	return nil
}

func validateOwnerID(raw string) (string, error) {
	ownerID := strings.TrimSpace(raw)
	if ownerID == "" {
		return "", ErrInvalidOwner
	}
	return ownerID, nil
}

func validateTitle(raw string) (string, error) {
	title := strings.TrimSpace(raw)
	n := utf8.RuneCountInString(title)
	if n == 0 || n > 120 {
		return "", ErrInvalidTitle
	}
	return title, nil
}
