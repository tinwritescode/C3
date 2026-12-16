// Command api is the Composition Root for C3.
//
// Composition Root Rule (SoC): main() ONLY loads typed config, initializes
// shared infrastructure (zap logger, PostgreSQL pool + startup auto-migrations,
// auth Verifier, Echo v4 + Huma v2 server), wires concrete feature slices
// (PostgresRepository -> Service -> Handler), and manages graceful shutdown.
// No business logic or SQL queries belong here.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"go.uber.org/zap"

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

	// 3. Build Echo v4 + Huma v2 (OpenAPI 3.1 + Scalar UI + BearerAuth) server.
	srv := httpserver.New(cfg, log)

	// 4. Initialize the configured Bearer JWT Verifier (Clerk or local dev HS256).
	verifier, err := wireAuth(cfg, srv, log.Named("auth"))
	if err != nil {
		return err
	}

	// 5. Wire protected API group with verified per-principal rate limiting and Idempotency-Key deduplication.
	protectedAPI := auth.RequireBearerAuth(srv.API(), verifier)
	if cfg.RateLimitRPS > 0 {
		protectedAPI.UseMiddleware(httpserver.NewPrincipalRateLimiter(srv.API(), cfg.RateLimitRPS, cfg.RateLimitBurst))
	}
	idempotencyStore := idempotency.NewPostgresStore(pool)
	protectedAPI.UseMiddleware(idempotency.Middleware(srv.API(), idempotencyStore, cfg.IdempotencyTTL, log.Named("idempotency")))

	// 6. Wire notes vertical feature slice: PostgresRepository (sqlc) -> Service -> Handler.
	noteRepo := note.NewPostgresRepository(pool)
	noteService := note.NewService(noteRepo, log.Named("note"))
	noteHandler := note.NewHandler(noteService, log.Named("note.http"))
	noteHandler.RegisterRoutes(protectedAPI)

	return srv.Run(ctx)
}

func wireAuth(cfg config.Config, srv *httpserver.Server, log *zap.Logger) (auth.Verifier, error) {
	switch cfg.AuthProvider {
	case config.AuthProviderClerk:
		verifier, err := auth.NewClerkVerifier(auth.ClerkConfig{
			SecretKey:         cfg.ClerkSecretKey,
			JWTKey:            cfg.ClerkJWTKey,
			AuthorizedParties: cfg.ClerkAuthorizedParties,
			ProxyURL:          cfg.ClerkProxyURL,
		})
		if err != nil {
			return nil, err
		}
		auth.RegisterMeRoute(srv.API(), verifier)
		log.Info("auth provider enabled", zap.String("provider", config.AuthProviderClerk))
		return verifier, nil

	default:
		tokenManager, err := auth.NewTokenManager(cfg.JWTSecret, cfg.JWTIssuer, cfg.JWTTTL)
		if err != nil {
			return nil, err
		}
		demoCreds := auth.DemoCredentials{}
		if cfg.AuthDemoEnabled {
			demoCreds = auth.DemoCredentials{
				Username: cfg.AuthDemoUsername,
				Password: cfg.AuthDemoPassword,
			}
		}
		auth.RegisterRoutes(srv.API(), tokenManager, demoCreds, log)
		log.Info("auth provider enabled", zap.String("provider", config.AuthProviderLocal))
		return tokenManager, nil
	}
}
