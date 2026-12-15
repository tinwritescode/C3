package config_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tinwritescode/C3/internal/config"
)

func TestLoadFromEnv(t *testing.T) {
	t.Setenv("APP_ENV", "production")
	t.Setenv("ADDR", ":9090")
	t.Setenv("CORS_ALLOW_ORIGINS", "https://a.example.com,https://b.example.com")
	t.Setenv("REQUEST_TIMEOUT", "7s")
	t.Setenv("DATABASE_URL", "postgres://user:pass@db:5432/app?sslmode=disable")
	t.Setenv("DB_AUTO_MIGRATE", "false")

	cfg, err := config.Load()
	require.NoError(t, err)

	assert.True(t, cfg.IsProduction())
	assert.Equal(t, ":9090", cfg.Addr)
	assert.Equal(t, []string{"https://a.example.com", "https://b.example.com"}, cfg.CORSAllowOrigins)
	assert.Equal(t, 7*time.Second, cfg.RequestTimeout)
	assert.Equal(t, "1M", cfg.BodyLimit)
	assert.Equal(t, "postgres://user:pass@db:5432/app?sslmode=disable", cfg.DatabaseURL)
	assert.False(t, cfg.DBAutoMigrate)
	assert.Equal(t, int32(20), cfg.DBMaxConns)
}
