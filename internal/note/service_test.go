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

// TestServiceLifecycle proves domain rules are testable with zero HTTP setup.
func TestServiceLifecycle(t *testing.T) {
	svc := note.NewService(note.NewMemoryRepository(), zap.NewNop())
	ctx := context.Background()

	_, err := svc.Create(ctx, note.CreateInput{Title: "   "})
	require.ErrorIs(t, err, note.ErrInvalidTitle)

	_, err = svc.Create(ctx, note.CreateInput{Title: strings.Repeat("a", 121)})
	require.ErrorIs(t, err, note.ErrInvalidTitle)

	created, err := svc.Create(ctx, note.CreateInput{
		Title: "  Use Battle-Tested Libraries  ",
		Body:  "Echo + Zap + Validator + Testify",
	})
	require.NoError(t, err)
	assert.Equal(t, "Use Battle-Tested Libraries", created.Title)

	got, err := svc.Get(ctx, created.ID)
	require.NoError(t, err)
	assert.Equal(t, created.ID, got.ID)

	items, err := svc.List(ctx)
	require.NoError(t, err)
	require.Len(t, items, 1)

	require.NoError(t, svc.Delete(ctx, created.ID))

	_, err = svc.Get(ctx, created.ID)
	require.ErrorIs(t, err, note.ErrNotFound)
}
