package config_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tinwritescode/C3/internal/config"
)

func TestLoadFromEnvLocalProvider(t *testing.T) {
	t.Setenv("APP_ENV", "production")
	t.Setenv("AUTH_PROVIDER", "local")
	t.Setenv("ADDR", ":9090")
	t.Setenv("CORS_ALLOW_ORIGINS", "https://a.example.com,https://b.example.com")
	t.Setenv("REQUEST_TIMEOUT", "7s")
	t.Setenv("JWT_SECRET", "super-secret-production-signing-key-32b")
	t.Setenv("JWT_ISSUER", "c3-prod")
	t.Setenv("JWT_TTL", "30m")
	t.Setenv("DATABASE_URL", "postgres://user:pass@db:5432/app?sslmode=disable")
	t.Setenv("DB_AUTO_MIGRATE", "false")

	cfg, err := config.Load()
	require.NoError(t, err)

	assert.True(t, cfg.IsProduction())
	assert.Equal(t, config.AuthProviderLocal, cfg.AuthProvider)
	assert.Equal(t, ":9090", cfg.Addr)
	assert.Equal(t, []string{"https://a.example.com", "https://b.example.com"}, cfg.CORSAllowOrigins)
	assert.Equal(t, 7*time.Second, cfg.RequestTimeout)
	assert.Equal(t, "1M", cfg.BodyLimit)
	assert.Equal(t, "super-secret-production-signing-key-32b", cfg.JWTSecret)
	assert.Equal(t, "c3-prod", cfg.JWTIssuer)
	assert.Equal(t, 30*time.Minute, cfg.JWTTTL)
	assert.Equal(t, "postgres://user:pass@db:5432/app?sslmode=disable", cfg.DatabaseURL)
	assert.False(t, cfg.DBAutoMigrate)
	assert.Equal(t, int32(20), cfg.DBMaxConns)
}

func TestLoadClerkProviderInProductionDoesNotRequireJWTSecret(t *testing.T) {
	t.Setenv("APP_ENV", "production")
	t.Setenv("AUTH_PROVIDER", " CLERK ")
	t.Setenv("CLERK_SECRET_KEY", "sk_live_example_key")
	t.Setenv("CLERK_AUTHORIZED_PARTIES", "https://app.tinwritescode.xyz,http://localhost:3000")

	cfg, err := config.Load()
	require.NoError(t, err)
	assert.Equal(t, config.AuthProviderClerk, cfg.AuthProvider)
	assert.Equal(t, "sk_live_example_key", cfg.ClerkSecretKey)
	assert.Equal(t, []string{"https://app.tinwritescode.xyz", "http://localhost:3000"}, cfg.ClerkAuthorizedParties)
}

func TestLoadRejectsClerkWithoutKeys(t *testing.T) {
	t.Setenv("AUTH_PROVIDER", "clerk")
	t.Setenv("CLERK_SECRET_KEY", "")
	t.Setenv("CLERK_JWT_KEY", "")

	_, err := config.Load()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "CLERK_SECRET_KEY")
}

func TestLoadRejectsUnsupportedAuthProvider(t *testing.T) {
	t.Setenv("AUTH_PROVIDER", "custom-invalid")

	_, err := config.Load()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "AUTH_PROVIDER")
}

func TestLoadRejectsDefaultJWTSecretInProduction(t *testing.T) {
	t.Setenv("APP_ENV", "production")
	t.Setenv("AUTH_PROVIDER", "local")
	t.Setenv("JWT_SECRET", config.DefaultJWTSecret)

	_, err := config.Load()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "JWT_SECRET")
}

func TestLoadRejectsShortJWTSecretInProduction(t *testing.T) {
	t.Setenv("APP_ENV", "production")
	t.Setenv("AUTH_PROVIDER", "local")
	t.Setenv("JWT_SECRET", "too-short-for-hs256")

	_, err := config.Load()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "32 bytes")
}

func TestListenAddrHonorsRailwayPort(t *testing.T) {
	cfg := config.Config{Addr: ":8080", Port: "3456"}
	assert.Equal(t, ":3456", cfg.ListenAddr())

	custom := config.Config{Addr: "127.0.0.1:9000", Port: "3456"}
	assert.Equal(t, "127.0.0.1:9000", custom.ListenAddr())
}
