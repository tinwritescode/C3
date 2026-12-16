package note

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tinwritescode/C3/internal/note/notesql"
	"github.com/tinwritescode/C3/internal/platform/pagination"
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
		CreatedAt: n.CreatedAt,
		Version:   n.Version,
		UpdatedAt: n.UpdatedAt,
		OwnerID:   n.OwnerID,
	})
	if err != nil {
		return fmt.Errorf("insert note: %w", err)
	}
	return nil
}

// GetByID fetches a single note owned by ownerID, returning ErrNotFound when absent.
func (r *PostgresRepository) GetByID(ctx context.Context, ownerID string, id uuid.UUID) (Note, error) {
	row, err := r.queries.GetNoteByID(ctx, notesql.GetNoteByIDParams{
		ID:      id,
		OwnerID: ownerID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Note{}, ErrNotFound
		}
		return Note{}, fmt.Errorf("select note %s: %w", id, err)
	}
	return toDomainNote(row), nil
}

// List returns an owner-scoped, keyset-paginated slice ordered by (created_at, id).
func (r *PostgresRepository) List(ctx context.Context, query ListQuery) ([]Note, error) {
	fetchLimit := int32(query.FetchLimit)
	if fetchLimit <= 0 {
		fetchLimit = int32(pagination.DefaultLimit + 1)
	}

	var (
		rows []notesql.Note
		err  error
	)
	if query.After == nil {
		rows, err = r.queries.ListNotesFirstPage(ctx, notesql.ListNotesFirstPageParams{
			OwnerID:   query.OwnerID,
			PageLimit: fetchLimit,
		})
	} else {
		rows, err = r.queries.ListNotesAfterCursor(ctx, notesql.ListNotesAfterCursorParams{
			OwnerID:         query.OwnerID,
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

// Update performs an atomic partial, optimistic-locked update scoped to owner_id.
// If no row matched, it checks owner-scoped existence to distinguish ErrNotFound vs ErrConflict.
func (r *PostgresRepository) Update(ctx context.Context, input UpdateInput, updatedAt time.Time) (Note, error) {
	expected := input.ExpectedVersions
	if expected == nil {
		expected = []int32{}
	}

	row, err := r.queries.UpdateNoteOptimistic(ctx, notesql.UpdateNoteOptimisticParams{
		Title:            nullableText(input.Title),
		Body:             nullableText(input.Body),
		UpdatedAt:        updatedAt,
		ID:               input.ID,
		OwnerID:          input.OwnerID,
		MatchAny:         input.MatchAnyVersion,
		ExpectedVersions: expected,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			exists, existsErr := r.queries.NoteExistsForOwner(ctx, notesql.NoteExistsForOwnerParams{
				ID:      input.ID,
				OwnerID: input.OwnerID,
			})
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

// Delete removes a note owned by ownerID, returning ErrNotFound if no row was affected.
func (r *PostgresRepository) Delete(ctx context.Context, ownerID string, id uuid.UUID) error {
	affected, err := r.queries.DeleteNote(ctx, notesql.DeleteNoteParams{
		ID:      id,
		OwnerID: ownerID,
	})
	if err != nil {
		return fmt.Errorf("delete note %s: %w", id, err)
	}
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

func nullableText(v *string) pgtype.Text {
	if v == nil {
		return pgtype.Text{}
	}
	return pgtype.Text{String: *v, Valid: true}
}

func toDomainNote(row notesql.Note) Note {
	return Note{
		ID:        row.ID,
		OwnerID:   row.OwnerID,
		Title:     row.Title,
		Body:      row.Body,
		Version:   row.Version,
		CreatedAt: row.CreatedAt,
		UpdatedAt: row.UpdatedAt,
	}
}
