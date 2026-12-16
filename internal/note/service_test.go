package note_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/tinwritescode/C3/internal/note"
)

// TestServiceLifecycle proves domain rules, owner isolation, partial PATCH,
// and optimistic locking are testable with zero HTTP setup.
func TestServiceLifecycle(t *testing.T) {
	svc := note.NewService(note.NewMemoryRepository(), zap.NewNop())
	ctx := context.Background()

	_, err := svc.Create(ctx, note.CreateInput{OwnerID: "", Title: "No owner"})
	require.ErrorIs(t, err, note.ErrInvalidOwner)

	_, err = svc.Create(ctx, note.CreateInput{OwnerID: "alice", Title: "   "})
	require.ErrorIs(t, err, note.ErrInvalidTitle)

	_, err = svc.Create(ctx, note.CreateInput{OwnerID: "alice", Title: strings.Repeat("a", 121)})
	require.ErrorIs(t, err, note.ErrInvalidTitle)

	// Unicode titles count runes (100 Vietnamese chars > 120 UTF-8 bytes must pass; 121 runes must fail).
	unicodeOK, err := svc.Create(ctx, note.CreateInput{OwnerID: "alice", Title: strings.Repeat("ệ", 100)})
	require.NoError(t, err)
	require.NoError(t, svc.Delete(ctx, "alice", unicodeOK.ID))

	_, err = svc.Create(ctx, note.CreateInput{OwnerID: "alice", Title: strings.Repeat("ệ", 121)})
	require.ErrorIs(t, err, note.ErrInvalidTitle)

	created, err := svc.Create(ctx, note.CreateInput{
		OwnerID: "alice",
		Title:   "  Use Battle-Tested Libraries  ",
		Body:    "Keep this body intact on title-only PATCH",
	})
	require.NoError(t, err)
	assert.Equal(t, "alice", created.OwnerID)
	assert.Equal(t, "Use Battle-Tested Libraries", created.Title)
	assert.Equal(t, int32(1), created.Version)

	// BOLA/IDOR isolation: bob cannot read, update, or delete alice's note.
	_, err = svc.Get(ctx, "bob", created.ID)
	require.ErrorIs(t, err, note.ErrNotFound)

	newTitle := "Updated Title"
	_, err = svc.Update(ctx, note.UpdateInput{
		ID:               created.ID,
		OwnerID:          "bob",
		Title:            &newTitle,
		ExpectedVersions: []int32{1},
	})
	require.ErrorIs(t, err, note.ErrNotFound)

	// Partial PATCH with only title preserves existing body.
	updated, err := svc.Update(ctx, note.UpdateInput{
		ID:               created.ID,
		OwnerID:          "alice",
		Title:            &newTitle,
		ExpectedVersions: []int32{1},
	})
	require.NoError(t, err)
	assert.Equal(t, int32(2), updated.Version)
	assert.Equal(t, "Updated Title", updated.Title)
	assert.Equal(t, "Keep this body intact on title-only PATCH", updated.Body)

	// Empty PATCH -> ErrEmptyUpdate.
	_, err = svc.Update(ctx, note.UpdateInput{
		ID:               created.ID,
		OwnerID:          "alice",
		ExpectedVersions: []int32{2},
	})
	require.ErrorIs(t, err, note.ErrEmptyUpdate)

	// Stale version fails with ErrConflict (optimistic locking).
	staleTitle := "Stale Write"
	_, err = svc.Update(ctx, note.UpdateInput{
		ID:               created.ID,
		OwnerID:          "alice",
		Title:            &staleTitle,
		ExpectedVersions: []int32{1},
	})
	require.ErrorIs(t, err, note.ErrConflict)

	page, err := svc.List(ctx, "alice", 20, "")
	require.NoError(t, err)
	require.Len(t, page.Items, 1)
	assert.False(t, page.HasMore)
	assert.Empty(t, page.NextCursor)

	bobPage, err := svc.List(ctx, "bob", 20, "")
	require.NoError(t, err)
	assert.Empty(t, bobPage.Items)

	require.ErrorIs(t, svc.Delete(ctx, "bob", created.ID), note.ErrNotFound)
	require.NoError(t, svc.Delete(ctx, "alice", created.ID))

	_, err = svc.Get(ctx, "alice", created.ID)
	require.ErrorIs(t, err, note.ErrNotFound)
}
