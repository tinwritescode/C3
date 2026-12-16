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

// DefaultJWTSecret is a local-development fallback secret.
// Production startup rejects this value so weak defaults never reach prod.
const DefaultJWTSecret = "dev-only-change-me-in-production-32bytes"

// MinProductionJWTSecretBytes enforces RFC 7518 §3.2 (HS256 requires at least 256 bits / 32 bytes).
const MinProductionJWTSecretBytes = 32

// Config holds all runtime settings for the HTTP service, JWT auth, and PostgreSQL pool.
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

	// JWT & authentication settings (echo-jwt/v4 + golang-jwt/jwt/v5 + OIDC + Passwordless).
	JWTSecret                  string        `env:"JWT_SECRET" envDefault:"dev-only-change-me-in-production-32bytes"`
	JWTIssuer                  string        `env:"JWT_ISSUER" envDefault:"c3-api"`
	JWTTTL                     time.Duration `env:"JWT_TTL" envDefault:"1h"`
	RefreshTokenTTL            time.Duration `env:"REFRESH_TOKEN_TTL" envDefault:"720h"`
	PasswordlessTTL            time.Duration `env:"PASSWORDLESS_TTL" envDefault:"10m"`
	PasswordlessMaxAttempts    int32         `env:"PASSWORDLESS_MAX_ATTEMPTS" envDefault:"5"`
	PasswordlessResendCooldown time.Duration `env:"PASSWORDLESS_RESEND_COOLDOWN" envDefault:"60s"`
	PublicBaseURL              string        `env:"PUBLIC_BASE_URL" envDefault:"http://localhost:8080"`
	FrontendBaseURL            string        `env:"FRONTEND_BASE_URL" envDefault:"http://localhost:4321"`
	AuthDemoEnabled            bool          `env:"AUTH_DEMO_ENABLED" envDefault:"false"`
	AuthDemoUsername           string        `env:"AUTH_DEMO_USERNAME" envDefault:"demo"`
	AuthDemoPassword           string        `env:"AUTH_DEMO_PASSWORD" envDefault:"demo1234"`

	// OpenID Connect (OIDC Core 1.0 + OAuth 2.1 PKCE S256) settings.
	// Leave client ID/secret empty until credentials are provisioned; C3 boots cleanly
	// and automatically enables each provider as soon as its credentials are configured.
	OIDCStateTTL               time.Duration `env:"OIDC_STATE_TTL" envDefault:"10m"`
	OIDCAllowedRedirectOrigins []string      `env:"OIDC_ALLOWED_REDIRECT_ORIGINS" envSeparator:","`
	OIDCGoogleClientID         string        `env:"OIDC_GOOGLE_CLIENT_ID"`
	OIDCGoogleClientSecret     string        `env:"OIDC_GOOGLE_CLIENT_SECRET"`
	OIDCGoogleRedirectURL      string        `env:"OIDC_GOOGLE_REDIRECT_URL"`
	OIDCCustomName             string        `env:"OIDC_CUSTOM_NAME"`
	OIDCCustomIssuerURL        string        `env:"OIDC_CUSTOM_ISSUER_URL"`
	OIDCCustomClientID         string        `env:"OIDC_CUSTOM_CLIENT_ID"`
	OIDCCustomClientSecret     string        `env:"OIDC_CUSTOM_CLIENT_SECRET"`
	OIDCCustomRedirectURL      string        `env:"OIDC_CUSTOM_REDIRECT_URL"`
	OIDCCustomTrustEmailLink   bool          `env:"OIDC_CUSTOM_TRUST_EMAIL_LINK" envDefault:"false"`

	// Pluggable transactional email settings for Passwordless OTP / Magic Link delivery.
	MailerProvider       string `env:"MAILER_PROVIDER" envDefault:"log"`
	MailerAllowLogInProd bool   `env:"MAILER_ALLOW_LOG_IN_PROD" envDefault:"false"`
	MailerFrom           string `env:"MAILER_FROM" envDefault:"C3 Auth <no-reply@c3.local>"`
	ResendAPIKey         string `env:"RESEND_API_KEY"`
	SMTPHost             string `env:"SMTP_HOST"`
	SMTPPort             int    `env:"SMTP_PORT" envDefault:"587"`
	SMTPUsername         string `env:"SMTP_USERNAME"`
	SMTPPassword         string `env:"SMTP_PASSWORD"`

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
	cfg.MailerProvider = strings.ToLower(strings.TrimSpace(cfg.MailerProvider))
	if cfg.IsProduction() {
		if cfg.JWTSecret == "" || cfg.JWTSecret == DefaultJWTSecret || len(cfg.JWTSecret) < MinProductionJWTSecretBytes {
			return Config{}, fmt.Errorf("JWT_SECRET must be set to a strong secret of at least %d bytes in production", MinProductionJWTSecretBytes)
		}
		if (cfg.MailerProvider == "" || cfg.MailerProvider == "log") && !cfg.MailerAllowLogInProd {
			return Config{}, fmt.Errorf("MAILER_PROVIDER=log is disabled in production to prevent OTP/magic-link log leakage (configure resend/smtp, or set MAILER_ALLOW_LOG_IN_PROD=true only for non-sensitive demos)")
		}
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
