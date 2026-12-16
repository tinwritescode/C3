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
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"go.uber.org/zap"

	"github.com/tinwritescode/C3/internal/config"
	"github.com/tinwritescode/C3/internal/identity"
	"github.com/tinwritescode/C3/internal/note"
	"github.com/tinwritescode/C3/internal/platform/auth"
	"github.com/tinwritescode/C3/internal/platform/database"
	"github.com/tinwritescode/C3/internal/platform/httpserver"
	"github.com/tinwritescode/C3/internal/platform/idempotency"
	"github.com/tinwritescode/C3/internal/platform/logger"
	"github.com/tinwritescode/C3/internal/platform/mailer"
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

	// 4. Initialize pluggable transactional mailer & optional OIDC providers (Google + custom OIDC).
	mailSender, err := mailer.NewFromConfig(cfg, log.Named("mailer"))
	if err != nil {
		return err
	}
	oidcProviders, err := initOIDCProviders(ctx, cfg, log.Named("oidc"))
	if err != nil {
		return err
	}

	// 5. Build Echo v4 + Huma v2 (OpenAPI 3.1 + Scalar UI + BearerAuth) server.
	srv := httpserver.New(cfg, log)
	demoCreds := auth.DemoCredentials{}
	if cfg.AuthDemoEnabled {
		demoCreds = auth.DemoCredentials{
			Username: cfg.AuthDemoUsername,
			Password: cfg.AuthDemoPassword,
		}
	}
	auth.RegisterRoutes(srv.API(), tokenManager, demoCreds, log.Named("auth"))

	// 6. Wire protected API group with verified per-principal rate limiting and Idempotency-Key deduplication.
	protectedAPI := auth.RequireBearerAuth(srv.API(), tokenManager)
	if cfg.RateLimitRPS > 0 {
		protectedAPI.UseMiddleware(httpserver.NewPrincipalRateLimiter(srv.API(), cfg.RateLimitRPS, cfg.RateLimitBurst))
	}
	idempotencyStore := idempotency.NewPostgresStore(pool)
	protectedAPI.UseMiddleware(idempotency.Middleware(srv.API(), idempotencyStore, cfg.IdempotencyTTL, log.Named("idempotency")))

	// 7. Wire identity feature slice (Passwordless OTP + Magic Link, Google/OIDC PKCE, Refresh Token rotation).
	identityRepo := identity.NewPostgresRepository(pool)
	identityService, err := identity.NewService(
		identityRepo,
		tokenManager,
		mailSender,
		oidcProviders,
		identity.ServiceConfig{
			FrontendBaseURL:            cfg.FrontendBaseURL,
			OTPSecret:                  cfg.JWTSecret,
			PasswordlessTTL:            cfg.PasswordlessTTL,
			PasswordlessMaxAttempt:     cfg.PasswordlessMaxAttempts,
			PasswordlessResendCooldown: cfg.PasswordlessResendCooldown,
			OIDCStateTTL:               cfg.OIDCStateTTL,
			RefreshTokenTTL:            cfg.RefreshTokenTTL,
			AllowedRedirectOrigins:     cfg.OIDCAllowedRedirectOrigins,
		},
		log.Named("identity"),
	)
	if err != nil {
		return err
	}
	secureCookies := cfg.IsProduction() || strings.HasPrefix(strings.ToLower(strings.TrimSpace(cfg.PublicBaseURL)), "https://")
	identityHandler := identity.NewHandler(identityService, secureCookies, log.Named("identity.http"))
	identityHandler.RegisterPublicRoutes(srv.API())
	identityHandler.RegisterProtectedRoutes(protectedAPI)

	// 8. Wire notes vertical feature slice: PostgresRepository (sqlc) -> Service -> Handler.
	noteRepo := note.NewPostgresRepository(pool)
	noteService := note.NewService(noteRepo, log.Named("note"))
	noteHandler := note.NewHandler(noteService, log.Named("note.http"))
	noteHandler.RegisterRoutes(protectedAPI)

	return srv.Run(ctx)
}

func initOIDCProviders(ctx context.Context, cfg config.Config, log *zap.Logger) ([]identity.OIDCProvider, error) {
	baseURL := strings.TrimRight(strings.TrimSpace(cfg.PublicBaseURL), "/")
	if baseURL == "" {
		baseURL = "http://localhost:8080"
	}
	oidcHTTP := &http.Client{Timeout: 10 * time.Second}
	initCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	var providers []identity.OIDCProvider
	hasGoogleID := strings.TrimSpace(cfg.OIDCGoogleClientID) != ""
	hasGoogleSecret := strings.TrimSpace(cfg.OIDCGoogleClientSecret) != ""
	if hasGoogleID != hasGoogleSecret {
		return nil, fmt.Errorf("incomplete Google OIDC config: both OIDC_GOOGLE_CLIENT_ID and OIDC_GOOGLE_CLIENT_SECRET are required")
	}
	if hasGoogleID && hasGoogleSecret {
		redirectURL := strings.TrimSpace(cfg.OIDCGoogleRedirectURL)
		if redirectURL == "" {
			redirectURL = baseURL + "/api/v1/auth/oidc/google/callback"
		}
		googleProv, err := identity.NewCoreOSOIDCProvider(initCtx, identity.OIDCProviderConfig{
			Name:         "google",
			DisplayName:  "Google",
			IssuerURL:    identity.GoogleIssuerURL,
			ClientID:     cfg.OIDCGoogleClientID,
			ClientSecret: cfg.OIDCGoogleClientSecret,
			RedirectURL:  redirectURL,
			HTTPClient:   oidcHTTP,
		})
		if err != nil {
			return nil, err
		}
		providers = append(providers, googleProv)
		log.Info("oidc provider enabled", zap.String("provider", "google"), zap.String("redirect_url", redirectURL))
	}

	customFields := []string{
		strings.TrimSpace(cfg.OIDCCustomName),
		strings.TrimSpace(cfg.OIDCCustomIssuerURL),
		strings.TrimSpace(cfg.OIDCCustomClientID),
		strings.TrimSpace(cfg.OIDCCustomClientSecret),
	}
	customSet := 0
	for _, f := range customFields {
		if f != "" {
			customSet++
		}
	}
	if customSet > 0 && customSet < len(customFields) {
		return nil, fmt.Errorf("incomplete custom OIDC config: OIDC_CUSTOM_NAME, OIDC_CUSTOM_ISSUER_URL, OIDC_CUSTOM_CLIENT_ID, and OIDC_CUSTOM_CLIENT_SECRET must all be set")
	}
	if customSet == len(customFields) {
		name := strings.ToLower(customFields[0])
		if name == "google" && hasGoogleID {
			return nil, fmt.Errorf("%w: %s", identity.ErrDuplicateProvider, name)
		}
		redirectURL := strings.TrimSpace(cfg.OIDCCustomRedirectURL)
		if redirectURL == "" {
			redirectURL = baseURL + "/api/v1/auth/oidc/" + name + "/callback"
		}
		customProv, err := identity.NewCoreOSOIDCProvider(initCtx, identity.OIDCProviderConfig{
			Name:                 name,
			IssuerURL:            cfg.OIDCCustomIssuerURL,
			ClientID:             cfg.OIDCCustomClientID,
			ClientSecret:         cfg.OIDCCustomClientSecret,
			RedirectURL:          redirectURL,
			TrustEmailForLinking: cfg.OIDCCustomTrustEmailLink,
			HTTPClient:           oidcHTTP,
		})
		if err != nil {
			return nil, err
		}
		providers = append(providers, customProv)
		log.Info("oidc provider enabled", zap.String("provider", name), zap.String("issuer", cfg.OIDCCustomIssuerURL))
	}

	return providers, nil
}
