package note_test

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/tinwritescode/C3/internal/config"
	"github.com/tinwritescode/C3/internal/note"
	"github.com/tinwritescode/C3/internal/platform/database"
	"github.com/tinwritescode/C3/migrations"
)

// TestPostgresRepositoryIntegration runs end-to-end auto-migrations, owner isolation,
// partial PATCH optimistic locking, and keyset cursor pagination against real PostgreSQL.
func TestPostgresRepositoryIntegration(t *testing.T) {
	dbURL := os.Getenv("TEST_DATABASE_URL")
	if dbURL == "" {
		t.Skip("skipping Postgres integration test: set TEST_DATABASE_URL to run")
	}

	ctx := context.Background()
	cfg := config.Config{
		DatabaseURL:       dbURL,
		DBMaxConns:        5,
		DBMinConns:        0,
		DBMaxConnLifetime: 5 * time.Minute,
		DBMaxConnIdleTime: 1 * time.Minute,
		DBConnectTimeout:  5 * time.Second,
	}

	pool, err := database.Connect(ctx, cfg, zap.NewNop())
	require.NoError(t, err)
	defer pool.Close()

	// Verify startup auto-migration runs cleanly and is idempotent on re-run.
	require.NoError(t, database.Migrate(ctx, pool, migrations.FS, zap.NewNop()))
	require.NoError(t, database.Migrate(ctx, pool, migrations.FS, zap.NewNop()))

	repo := note.NewPostgresRepository(pool)
	svc := note.NewService(repo, zap.NewNop())

	created, err := svc.Create(ctx, note.CreateInput{
		OwnerID: "alice",
		Title:   "PostgreSQL Integration",
		Body:    "Preserved across partial PATCH",
	})
	require.NoError(t, err)

	got, err := svc.Get(ctx, "alice", created.ID)
	require.NoError(t, err)
	assert.Equal(t, created.ID, got.ID)
	assert.Equal(t, "alice", got.OwnerID)
	assert.Equal(t, int32(1), got.Version)

	// BOLA/IDOR isolation at SQL layer: bob cannot read alice's row.
	_, err = svc.Get(ctx, "bob", created.ID)
	require.ErrorIs(t, err, note.ErrNotFound)

	// Partial PATCH (title only) preserves existing body and increments version.
	updatedTitle := "PostgreSQL Updated"
	updated, err := svc.Update(ctx, note.UpdateInput{
		ID:               created.ID,
		OwnerID:          "alice",
		Title:            &updatedTitle,
		ExpectedVersions: []int32{1},
	})
	require.NoError(t, err)
	assert.Equal(t, int32(2), updated.Version)
	assert.Equal(t, "Preserved across partial PATCH", updated.Body)

	staleTitle := "Stale Update"
	_, err = svc.Update(ctx, note.UpdateInput{
		ID:               created.ID,
		OwnerID:          "alice",
		Title:            &staleTitle,
		ExpectedVersions: []int32{1},
	})
	require.ErrorIs(t, err, note.ErrConflict)

	created2, err := svc.Create(ctx, note.CreateInput{
		OwnerID: "alice",
		Title:   "PostgreSQL Cursor Page 2",
		Body:    "Keyset pagination verified with sqlc",
	})
	require.NoError(t, err)

	page1, err := svc.List(ctx, "alice", 1, "")
	require.NoError(t, err)
	require.Len(t, page1.Items, 1)
	assert.True(t, page1.HasMore)
	require.NotEmpty(t, page1.NextCursor)

	page2, err := svc.List(ctx, "alice", 1, page1.NextCursor)
	require.NoError(t, err)
	require.Len(t, page2.Items, 1)
	assert.NotEqual(t, page1.Items[0].ID, page2.Items[0].ID)

	require.NoError(t, svc.Delete(ctx, "alice", created.ID))
	require.NoError(t, svc.Delete(ctx, "alice", created2.ID))

	_, err = svc.Get(ctx, "alice", created.ID)
	require.ErrorIs(t, err, note.ErrNotFound)
}
