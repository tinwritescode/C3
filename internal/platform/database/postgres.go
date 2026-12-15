// Package database manages PostgreSQL connection pooling (pgxpool) and
// startup automatic schema migrations (pressly/goose/v3 with advisory locks).
package database

import (
	"context"
	"fmt"
	"io/fs"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/lock"
	"go.uber.org/zap"

	"github.com/tinwritescode/C3/internal/config"
)

// Connect creates and verifies a PostgreSQL connection pool using pgx/v5.
func Connect(ctx context.Context, cfg config.Config, log *zap.Logger) (*pgxpool.Pool, error) {
	poolCfg, err := pgxpool.ParseConfig(cfg.DatabaseURL)
	if err != nil {
		return nil, fmt.Errorf("parse database url: %w", err)
	}

	poolCfg.MaxConns = cfg.DBMaxConns
	poolCfg.MinConns = cfg.DBMinConns
	poolCfg.MaxConnLifetime = cfg.DBMaxConnLifetime
	poolCfg.MaxConnIdleTime = cfg.DBMaxConnIdleTime

	connectCtx, cancel := context.WithTimeout(ctx, cfg.DBConnectTimeout)
	defer cancel()

	pool, err := pgxpool.NewWithConfig(connectCtx, poolCfg)
	if err != nil {
		return nil, fmt.Errorf("create pgx pool: %w", err)
	}

	if err := pool.Ping(connectCtx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping postgres: %w", err)
	}

	if log != nil {
		log.Info("connected to postgresql",
			zap.Int32("max_conns", poolCfg.MaxConns),
			zap.Int32("min_conns", poolCfg.MinConns),
		)
	}
	return pool, nil
}

// Migrate runs all pending SQL migrations automatically at server startup.
// It uses a PostgreSQL session-level advisory lock so multiple replicas booting
// simultaneously during rolling deployments never race on schema changes.
func Migrate(ctx context.Context, pool *pgxpool.Pool, migrationsFS fs.FS, log *zap.Logger) error {
	sqlDB := stdlib.OpenDBFromPool(pool)
	defer func() { _ = sqlDB.Close() }()

	locker, err := lock.NewPostgresSessionLocker()
	if err != nil {
		return fmt.Errorf("create postgres migration locker: %w", err)
	}

	provider, err := goose.NewProvider(
		goose.DialectPostgres,
		sqlDB,
		migrationsFS,
		goose.WithSessionLocker(locker),
	)
	if err != nil {
		return fmt.Errorf("create goose migration provider: %w", err)
	}

	start := time.Now()
	results, err := provider.Up(ctx)
	if err != nil {
		return fmt.Errorf("apply database migrations: %w", err)
	}

	if log != nil {
		if len(results) == 0 {
			log.Info("database schema is up to date")
		} else {
			for _, res := range results {
				log.Info("applied database migration",
					zap.Int64("version", res.Source.Version),
					zap.String("path", res.Source.Path),
					zap.Duration("duration", res.Duration),
				)
			}
			log.Info("database migrations completed",
				zap.Int("applied", len(results)),
				zap.Duration("total_duration", time.Since(start)),
			)
		}
	}
	return nil
}
