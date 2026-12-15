package note

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tinwritescode/C3/internal/note/notesql"
)

// Compile-time check ensuring PostgresRepository satisfies the domain Repository seam.
var _ Repository = (*PostgresRepository)(nil)

// PostgresRepository is the PostgreSQL persistence adapter powered by sqlc + pgx/v5.
// SQL queries live in internal/note/sql/queries.sql and are compiled into type-safe
// Go methods in internal/note/notesql — zero hand-written rows.Scan boilerplate.
// Because Service depends only on the Repository interface, sqlc types never leak
// into the domain layer.
type PostgresRepository struct {
	queries *notesql.Queries
}

// NewPostgresRepository constructs a PostgreSQL-backed note repository.
func NewPostgresRepository(pool *pgxpool.Pool) *PostgresRepository {
	return &PostgresRepository{
		queries: notesql.New(pool),
	}
}

// Create inserts a new note row into PostgreSQL.
func (r *PostgresRepository) Create(ctx context.Context, n Note) error {
	err := r.queries.CreateNote(ctx, notesql.CreateNoteParams{
		ID:        n.ID,
		Title:     n.Title,
		Body:      n.Body,
		Version:   n.Version,
		CreatedAt: n.CreatedAt,
		UpdatedAt: n.UpdatedAt,
	})
	if err != nil {
		return fmt.Errorf("insert note: %w", err)
	}
	return nil
}

// GetByID fetches a single note by UUID, returning ErrNotFound when absent.
func (r *PostgresRepository) GetByID(ctx context.Context, id uuid.UUID) (Note, error) {
	row, err := r.queries.GetNoteByID(ctx, id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Note{}, ErrNotFound
		}
		return Note{}, fmt.Errorf("select note %s: %w", id, err)
	}
	return toDomainNote(row), nil
}

// List returns a keyset-paginated slice of notes ordered chronologically by (created_at, id).
func (r *PostgresRepository) List(ctx context.Context, query ListQuery) ([]Note, error) {
	fetchLimit := int32(query.FetchLimit)
	if fetchLimit <= 0 {
		fetchLimit = 21
	}

	var (
		rows []notesql.Note
		err  error
	)
	if query.After == nil {
		rows, err = r.queries.ListNotesFirstPage(ctx, fetchLimit)
	} else {
		rows, err = r.queries.ListNotesAfterCursor(ctx, notesql.ListNotesAfterCursorParams{
			CursorCreatedAt: query.After.CreatedAt,
			CursorID:        query.After.ID,
			PageLimit:       fetchLimit,
		})
	}
	if err != nil {
		return nil, fmt.Errorf("list notes: %w", err)
	}

	notes := make([]Note, 0, len(rows))
	for _, row := range rows {
		notes = append(notes, toDomainNote(row))
	}
	return notes, nil
}

// Update performs an atomic optimistic-locked update (WHERE id=$1 AND version=$2).
// If no row matched, it checks existence to distinguish ErrNotFound vs ErrConflict.
func (r *PostgresRepository) Update(ctx context.Context, input UpdateInput, updatedAt time.Time) (Note, error) {
	row, err := r.queries.UpdateNoteOptimistic(ctx, notesql.UpdateNoteOptimisticParams{
		Title:           input.Title,
		Body:            input.Body,
		UpdatedAt:       updatedAt,
		ID:              input.ID,
		ExpectedVersion: input.Version,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			exists, existsErr := r.queries.NoteExists(ctx, input.ID)
			if existsErr != nil {
				return Note{}, fmt.Errorf("check note existence %s: %w", input.ID, existsErr)
			}
			if !exists {
				return Note{}, ErrNotFound
			}
			return Note{}, ErrConflict
		}
		return Note{}, fmt.Errorf("update note %s: %w", input.ID, err)
	}
	return toDomainNote(row), nil
}

// Delete removes a note by UUID, returning ErrNotFound if no row was affected.
func (r *PostgresRepository) Delete(ctx context.Context, id uuid.UUID) error {
	affected, err := r.queries.DeleteNote(ctx, id)
	if err != nil {
		return fmt.Errorf("delete note %s: %w", id, err)
	}
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

func toDomainNote(row notesql.Note) Note {
	return Note{
		ID:        row.ID,
		Title:     row.Title,
		Body:      row.Body,
		Version:   row.Version,
		CreatedAt: row.CreatedAt,
		UpdatedAt: row.UpdatedAt,
	}
}
