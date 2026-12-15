package note

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"time"
)

// Service owns note business rules and orchestrates persistence.
// Notice: this file has ZERO net/http or c3 imports — it is 100% transport-agnostic.
type Service struct {
	repo  Repository
	now   func() time.Time
	seqID atomic.Uint64
}

// NewService injects the Repository dependency explicitly (no package globals).
func NewService(repo Repository) *Service {
	return &Service{
		repo: repo,
		now:  func() time.Time { return time.Now().UTC() },
	}
}

func (s *Service) Create(ctx context.Context, input CreateInput) (Note, error) {
	title := strings.TrimSpace(input.Title)
	if len(title) == 0 || len(title) > 120 {
		return Note{}, ErrInvalidTitle
	}

	n := Note{
		ID:        fmt.Sprintf("note-%d", s.seqID.Add(1)),
		Title:     title,
		Body:      strings.TrimSpace(input.Body),
		CreatedAt: s.now(),
	}

	if err := s.repo.Create(ctx, n); err != nil {
		return Note{}, err
	}
	return n, nil
}

func (s *Service) Get(ctx context.Context, id string) (Note, error) {
	return s.repo.GetByID(ctx, strings.TrimSpace(id))
}

func (s *Service) List(ctx context.Context) ([]Note, error) {
	return s.repo.List(ctx)
}

func (s *Service) Delete(ctx context.Context, id string) error {
	return s.repo.Delete(ctx, strings.TrimSpace(id))
}
