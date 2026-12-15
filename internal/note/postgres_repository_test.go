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

// TestPostgresRepositoryIntegration runs end-to-end auto-migrations and CRUD
// against a real PostgreSQL instance when TEST_DATABASE_URL is provided.
func TestPostgresRepositoryIntegration(t *testing.T) {
	dbURL := os.Getenv("TEST_DATABASE_URL")
	if dbURL == "" {
		t.Skip("skipping Postgres integration test: set TEST_DATABASE_URL to run")
	}

	ctx := context.Background()
	cfg := config.Config{
		DatabaseURL:       dbURL,
		DBMaxConns:        5,
		DBMinConns:        1,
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
		Title: "PostgreSQL Integration",
		Body:  "Verified with pgx/v5 + goose/v3 auto-migration",
	})
	require.NoError(t, err)

	got, err := svc.Get(ctx, created.ID)
	require.NoError(t, err)
	assert.Equal(t, created.ID, got.ID)
	assert.Equal(t, "PostgreSQL Integration", got.Title)
	assert.Equal(t, int32(1), got.Version)

	updated, err := svc.Update(ctx, note.UpdateInput{
		ID:      created.ID,
		Title:   "PostgreSQL Updated",
		Body:    "Optimistic lock succeeded",
		Version: 1,
	})
	require.NoError(t, err)
	assert.Equal(t, int32(2), updated.Version)

	_, err = svc.Update(ctx, note.UpdateInput{
		ID:      created.ID,
		Title:   "Stale Update",
		Version: 1,
	})
	require.ErrorIs(t, err, note.ErrConflict)

	created2, err := svc.Create(ctx, note.CreateInput{
		Title: "PostgreSQL Cursor Page 2",
		Body:  "Keyset pagination verified with sqlc",
	})
	require.NoError(t, err)

	page1, err := svc.List(ctx, 1, "")
	require.NoError(t, err)
	require.Len(t, page1.Items, 1)
	assert.True(t, page1.HasMore)
	require.NotEmpty(t, page1.NextCursor)

	page2, err := svc.List(ctx, 1, page1.NextCursor)
	require.NoError(t, err)
	require.Len(t, page2.Items, 1)
	assert.NotEqual(t, page1.Items[0].ID, page2.Items[0].ID)

	require.NoError(t, svc.Delete(ctx, created.ID))
	require.NoError(t, svc.Delete(ctx, created2.ID))

	_, err = svc.Get(ctx, created.ID)
	require.ErrorIs(t, err, note.ErrNotFound)
}
