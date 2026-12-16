// Command api is the Composition Root for C3.
//
// Composition Root Rule (SoC): main() ONLY loads typed config, initializes
// shared infrastructure (zap logger, PostgreSQL pool + startup auto-migrations,
// JWT token manager, Echo v4 + Huma v2 server), wires concrete feature slices
// (PostgresRepository -> Service -> Handler), and manages graceful shutdown.
// No business logic or SQL queries belong here.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/tinwritescode/C3/internal/config"
	"github.com/tinwritescode/C3/internal/note"
	"github.com/tinwritescode/C3/internal/platform/auth"
	"github.com/tinwritescode/C3/internal/platform/database"
	"github.com/tinwritescode/C3/internal/platform/httpserver"
	"github.com/tinwritescode/C3/internal/platform/idempotency"
	"github.com/tinwritescode/C3/internal/platform/logger"
	"github.com/tinwritescode/C3/migrations"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "c3 exited with error: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	log, err := logger.New(cfg.IsProduction())
	if err != nil {
		return err
	}
	defer func() { _ = log.Sync() }()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// 1. Connect to PostgreSQL pool (pgx/v5).
	pool, err := database.Connect(ctx, cfg, log.Named("database"))
	if err != nil {
		return err
	}
	defer pool.Close()

	// 2. Automatically run embedded SQL migrations on startup (protected by
	//    PostgreSQL session advisory locks for safe multi-replica rollouts).
	if cfg.DBAutoMigrate {
		if err := database.Migrate(ctx, pool, migrations.FS, log.Named("migrations")); err != nil {
			return err
		}
	}

	// 3. Initialize JWT TokenManager (golang-jwt/jwt/v5 + echo-jwt/v4).
	tokenManager, err := auth.NewTokenManager(cfg.JWTSecret, cfg.JWTIssuer, cfg.JWTTTL)
	if err != nil {
		return err
	}

	// 4. Build Echo v4 + Huma v2 (OpenAPI 3.1 + Scalar UI + BearerAuth) server.
	srv := httpserver.New(cfg, log)
	auth.RegisterRoutes(srv.API(), tokenManager, auth.DemoCredentials{
		Username: cfg.AuthDemoUsername,
		Password: cfg.AuthDemoPassword,
	}, log.Named("auth"))

	// 5. Wire protected vertical feature slice: PostgresRepository (sqlc) -> Service -> Handler,
	//    with verified per-principal rate limiting and PostgreSQL-backed Idempotency-Key deduplication.
	protectedAPI := auth.RequireBearerAuth(srv.API(), tokenManager)
	if cfg.RateLimitRPS > 0 {
		protectedAPI.UseMiddleware(httpserver.NewPrincipalRateLimiter(srv.API(), cfg.RateLimitRPS, cfg.RateLimitBurst))
	}
	idempotencyStore := idempotency.NewPostgresStore(pool)
	protectedAPI.UseMiddleware(idempotency.Middleware(srv.API(), idempotencyStore, cfg.IdempotencyTTL, log.Named("idempotency")))

	noteRepo := note.NewPostgresRepository(pool)
	noteService := note.NewService(noteRepo, log.Named("note"))
	noteHandler := note.NewHandler(noteService, log.Named("note.http"))
	noteHandler.RegisterRoutes(protectedAPI)

	return srv.Run(ctx)
}
