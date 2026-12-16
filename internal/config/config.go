// Package config loads strongly-typed application settings from environment
// variables using caarlos0/env and joho/godotenv instead of manual os.Getenv calls.
package config

import (
	"fmt"
	"strings"
	"time"

	"github.com/caarlos0/env/v11"
	"github.com/joho/godotenv"
)

const (
	// AuthProviderLocal verifies HS256 JWTs issued locally via POST /api/v1/auth/token
	// (default for zero-setup local development and Scalar testing).
	AuthProviderLocal = "local"
	// AuthProviderClerk verifies session JWTs issued by Clerk using github.com/clerk/clerk-sdk-go/v2.
	AuthProviderClerk = "clerk"
)

// DefaultJWTSecret is a local-development fallback secret.
// Production startup rejects this value when AUTH_PROVIDER=local so weak defaults never reach prod.
const DefaultJWTSecret = "dev-only-change-me-in-production-32bytes"

// MinProductionJWTSecretBytes enforces RFC 7518 §3.2 (HS256 requires at least 256 bits / 32 bytes).
const MinProductionJWTSecretBytes = 32

// Config holds all runtime settings for the HTTP service, authentication, and PostgreSQL pool.
type Config struct {
	AppEnv             string        `env:"APP_ENV" envDefault:"development"`
	Addr               string        `env:"ADDR" envDefault:":8080"`
	Port               string        `env:"PORT"`
	BodyLimit          string        `env:"BODY_LIMIT" envDefault:"1M"`
	CORSAllowOrigins   []string      `env:"CORS_ALLOW_ORIGINS" envSeparator:"," envDefault:"*"`
	ReadTimeout        time.Duration `env:"READ_TIMEOUT" envDefault:"10s"`
	WriteTimeout       time.Duration `env:"WRITE_TIMEOUT" envDefault:"30s"`
	IdleTimeout        time.Duration `env:"IDLE_TIMEOUT" envDefault:"60s"`
	RequestTimeout     time.Duration `env:"REQUEST_TIMEOUT" envDefault:"15s"`
	ShutdownTimeout    time.Duration `env:"SHUTDOWN_TIMEOUT" envDefault:"10s"`
	RateLimitRPS       float64       `env:"RATE_LIMIT_RPS" envDefault:"20"`
	RateLimitBurst     int           `env:"RATE_LIMIT_BURST" envDefault:"40"`
	AuthRateLimitRPS   float64       `env:"AUTH_RATE_LIMIT_RPS" envDefault:"2"`
	AuthRateLimitBurst int           `env:"AUTH_RATE_LIMIT_BURST" envDefault:"5"`
	TrustProxyHeaders  bool          `env:"TRUST_PROXY_HEADERS" envDefault:"false"`
	IdempotencyTTL     time.Duration `env:"IDEMPOTENCY_TTL" envDefault:"24h"`

	// Authentication provider ("clerk" for managed auth or "local" for zero-setup dev HS256 JWTs).
	AuthProvider string `env:"AUTH_PROVIDER" envDefault:"local"`

	// Clerk managed authentication settings (used when AUTH_PROVIDER=clerk).
	ClerkSecretKey         string   `env:"CLERK_SECRET_KEY"`
	ClerkJWTKey            string   `env:"CLERK_JWT_KEY"`
	ClerkAuthorizedParties []string `env:"CLERK_AUTHORIZED_PARTIES" envSeparator:","`
	ClerkProxyURL          string   `env:"CLERK_PROXY_URL"`

	// Local HS256 JWT settings (used when AUTH_PROVIDER=local).
	JWTSecret        string        `env:"JWT_SECRET" envDefault:"dev-only-change-me-in-production-32bytes"`
	JWTIssuer        string        `env:"JWT_ISSUER" envDefault:"c3-api"`
	JWTTTL           time.Duration `env:"JWT_TTL" envDefault:"1h"`
	AuthDemoEnabled  bool          `env:"AUTH_DEMO_ENABLED" envDefault:"false"`
	AuthDemoUsername string        `env:"AUTH_DEMO_USERNAME" envDefault:"demo"`
	AuthDemoPassword string        `env:"AUTH_DEMO_PASSWORD" envDefault:"demo1234"`

	// PostgreSQL & startup migration settings.
	DatabaseURL       string        `env:"DATABASE_URL" envDefault:"postgres://postgres:postgres@localhost:5432/c3?sslmode=disable"`
	DBAutoMigrate     bool          `env:"DB_AUTO_MIGRATE" envDefault:"true"`
	DBMaxConns        int32         `env:"DB_MAX_CONNS" envDefault:"20"`
	DBMinConns        int32         `env:"DB_MIN_CONNS" envDefault:"0"`
	DBMaxConnLifetime time.Duration `env:"DB_MAX_CONN_LIFETIME" envDefault:"1h"`
	DBMaxConnIdleTime time.Duration `env:"DB_MAX_CONN_IDLE_TIME" envDefault:"30m"`
	DBConnectTimeout  time.Duration `env:"DB_CONNECT_TIMEOUT" envDefault:"10s"`
}

// Load reads an optional .env file (useful for local development) and parses
// environment variables into a validated Config struct.
func Load() (Config, error) {
	// Missing .env in containers/CI is expected; only real parse errors matter.
	_ = godotenv.Load()

	cfg, err := env.ParseAs[Config]()
	if err != nil {
		return Config{}, fmt.Errorf("parse config from env: %w", err)
	}

	cfg.AuthProvider = strings.ToLower(strings.TrimSpace(cfg.AuthProvider))
	switch cfg.AuthProvider {
	case AuthProviderClerk:
		if strings.TrimSpace(cfg.ClerkSecretKey) == "" && strings.TrimSpace(cfg.ClerkJWTKey) == "" {
			return Config{}, fmt.Errorf("AUTH_PROVIDER=clerk requires CLERK_SECRET_KEY or CLERK_JWT_KEY")
		}
	case AuthProviderLocal:
		if cfg.IsProduction() {
			if cfg.JWTSecret == "" || cfg.JWTSecret == DefaultJWTSecret || len(cfg.JWTSecret) < MinProductionJWTSecretBytes {
				return Config{}, fmt.Errorf("JWT_SECRET must be set to a strong secret of at least %d bytes in production", MinProductionJWTSecretBytes)
			}
		}
	default:
		return Config{}, fmt.Errorf("unsupported AUTH_PROVIDER %q (expected %q or %q)", cfg.AuthProvider, AuthProviderClerk, AuthProviderLocal)
	}

	return cfg, nil
}

// IsProduction reports whether the app is running in production mode.
func (c Config) IsProduction() bool {
	return c.AppEnv == "production"
}

// ListenAddr returns the TCP address to bind. Platform PaaS hosts like Railway
// inject PORT; when ADDR is not explicitly customized, PORT takes precedence.
func (c Config) ListenAddr() string {
	if c.Port != "" && (c.Addr == "" || c.Addr == ":8080") {
		return ":" + c.Port
	}
	if c.Addr == "" {
		return ":8080"
	}
	return c.Addr
}
