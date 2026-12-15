package database_test

import (
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/require"

	"github.com/tinwritescode/C3/internal/platform/database"
	"github.com/tinwritescode/C3/migrations"
)

func TestRepoMigrationsFollowSafeDropPolicy(t *testing.T) {
	require.NoError(t, database.ValidateMigrations(migrations.FS))
}

func TestValidateMigrationsSafeDropGuard(t *testing.T) {
	t.Run("rejects direct DROP TABLE in goose Up", func(t *testing.T) {
		fsys := fstest.MapFS{
			"00001_create_legacy.sql": &fstest.MapFile{
				Data: []byte("-- +goose Up\nCREATE TABLE legacy (id INT);\n-- +goose Down\nDROP TABLE legacy;\n"),
			},
			"00002_drop_legacy.sql": &fstest.MapFile{
				Data: []byte("-- +goose Up\nDROP TABLE IF EXISTS legacy;\n"),
			},
		}
		err := database.ValidateMigrations(fsys)
		require.Error(t, err)
		require.Contains(t, err.Error(), "safe-drop")
	})

	t.Run("rejects direct ALTER TABLE DROP COLUMN in goose Up", func(t *testing.T) {
		fsys := fstest.MapFS{
			"00001_create_notes.sql": &fstest.MapFile{
				Data: []byte("-- +goose Up\nCREATE TABLE notes (id INT, legacy_col TEXT);\n"),
			},
			"00002_drop_col.sql": &fstest.MapFile{
				Data: []byte("-- +goose Up\nALTER TABLE notes DROP COLUMN legacy_col;\n"),
			},
		}
		err := database.ValidateMigrations(fsys)
		require.Error(t, err)
	})

	t.Run("allows two-phase Deprecate-before-Drop with valid earlier deprecation version", func(t *testing.T) {
		fsys := fstest.MapFS{
			"00001_create_legacy.sql": &fstest.MapFile{
				Data: []byte("-- +goose Up\nCREATE TABLE legacy (id INT);\n"),
			},
			"00002_deprecate_legacy.sql": &fstest.MapFile{
				Data: []byte("-- +goose Up\nCOMMENT ON TABLE legacy IS 'DEPRECATED: unused since v1.2.0';\n"),
			},
			"00003_drop_legacy.sql": &fstest.MapFile{
				Data: []byte("-- +goose Up\n-- safe-drop: deprecated-in=00002 confirmed-unused-in-all-envs\nDROP TABLE IF EXISTS legacy;\n"),
			},
		}
		require.NoError(t, database.ValidateMigrations(fsys))
	})

	t.Run("rejects safe-drop referencing non-existent or future version", func(t *testing.T) {
		fsys := fstest.MapFS{
			"00001_create_legacy.sql": &fstest.MapFile{
				Data: []byte("-- +goose Up\nCREATE TABLE legacy (id INT);\n"),
			},
			"00002_drop_legacy.sql": &fstest.MapFile{
				Data: []byte("-- +goose Up\n-- safe-drop: deprecated-in=00099 confirmed-unused-in-all-envs\nDROP TABLE IF EXISTS legacy;\n"),
			},
		}
		require.Error(t, database.ValidateMigrations(fsys))
	})
}
