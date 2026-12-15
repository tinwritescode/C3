// Package config loads strongly-typed application settings from environment
// variables using caarlos0/env and joho/godotenv instead of manual os.Getenv calls.
package config

import (
	"fmt"
	"time"

	"github.com/caarlos0/env/v11"
	"github.com/joho/godotenv"
)

// Config holds all runtime settings for the HTTP service and PostgreSQL pool.
type Config struct {
	AppEnv           string        `env:"APP_ENV" envDefault:"development"`
	Addr             string        `env:"ADDR" envDefault:":8080"`
	BodyLimit        string        `env:"BODY_LIMIT" envDefault:"1M"`
	CORSAllowOrigins []string      `env:"CORS_ALLOW_ORIGINS" envSeparator:"," envDefault:"*"`
	ReadTimeout      time.Duration `env:"READ_TIMEOUT" envDefault:"10s"`
	WriteTimeout     time.Duration `env:"WRITE_TIMEOUT" envDefault:"30s"`
	IdleTimeout      time.Duration `env:"IDLE_TIMEOUT" envDefault:"60s"`
	RequestTimeout   time.Duration `env:"REQUEST_TIMEOUT" envDefault:"15s"`
	ShutdownTimeout  time.Duration `env:"SHUTDOWN_TIMEOUT" envDefault:"10s"`

	// PostgreSQL & startup migration settings.
	DatabaseURL       string        `env:"DATABASE_URL" envDefault:"postgres://postgres:postgres@localhost:5432/c3?sslmode=disable"`
	DBAutoMigrate     bool          `env:"DB_AUTO_MIGRATE" envDefault:"true"`
	DBMaxConns        int32         `env:"DB_MAX_CONNS" envDefault:"20"`
	DBMinConns        int32         `env:"DB_MIN_CONNS" envDefault:"2"`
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
	return cfg, nil
}

// IsProduction reports whether the app is running in production mode.
func (c Config) IsProduction() bool {
	return c.AppEnv == "production"
}
