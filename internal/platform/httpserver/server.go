// Package httpserver wires Echo v4, Huma v2 (OpenAPI 3.1 + Scalar UI),
// battle-tested middlewares, Zap structured logging, and graceful shutdown.
package httpserver

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humaecho"
	"github.com/labstack/echo/v4"
	echomw "github.com/labstack/echo/v4/middleware"
	"go.uber.org/zap"

	"github.com/tinwritescode/C3/internal/config"
	"github.com/tinwritescode/C3/internal/platform/auth"
)

// Server owns the configured Echo v4 engine, Huma v2 OpenAPI 3.1 API, and
// HTTP server lifecycle.
type Server struct {
	echo *echo.Echo
	api  huma.API
	cfg  config.Config
	log  *zap.Logger
}

type healthOutput struct {
	Body struct {
		Status string `json:"status" example:"ok" doc:"Current service health status"`
	}
}

// New builds a production-ready Echo v4 + Huma v2 server with:
//   - Echo middlewares: RequestID, Zap RequestLogger, Zap Recover, BodyLimit, CORS, ContextTimeout
//   - Huma v2 OpenAPI 3.1 specs at /openapi.json and /openapi.yaml
//   - Modern Scalar interactive API reference UI at /docs (no Swagger UI)
func New(cfg config.Config, log *zap.Logger) *Server {
	if log == nil {
		log = zap.NewNop()
	}
	e := echo.New()
	e.HideBanner = true
	e.HidePort = true
	if cfg.TrustProxyHeaders {
		// Trust X-Forwarded-For / X-Forwarded-Proto from reverse proxies (e.g., Railway edge,
		// which may connect over RFC 6598 100.64.0.0/10 CGNAT addresses) so rate-limit buckets
		// and HTTPS HSTS headers work accurately behind the proxy.
		_, anyIPv4, _ := net.ParseCIDR("0.0.0.0/0")
		_, anyIPv6, _ := net.ParseCIDR("::/0")
		trustAllProxies := []echo.TrustOption{
			echo.TrustIPRange(anyIPv4),
			echo.TrustIPRange(anyIPv6),
		}
		e.IPExtractor = echo.ExtractIPFromXFFHeader(trustAllProxies...)
		e.SchemeExtractor = echo.ExtractSchemeFromHeaders(trustAllProxies...)
	} else {
		e.IPExtractor = echo.ExtractIPDirect()
		e.SchemeExtractor = echo.ExtractSchemeDirect()
	}
	e.HTTPErrorHandler = NewErrorHandler(log)

	// Cross-cutting concerns wired once via Echo's well-maintained middleware.
	// Log URIPath (never raw query string) so sensitive query parameters never leak into logs.
	e.Use(echomw.RequestID())
	e.Use(echomw.RequestLoggerWithConfig(echomw.RequestLoggerConfig{
		LogURIPath:   true,
		LogStatus:    true,
		LogMethod:    true,
		LogLatency:   true,
		LogRequestID: true,
		LogError:     true,
		HandleError:  true,
		LogValuesFunc: func(_ echo.Context, v echomw.RequestLoggerValues) error {
			fields := []zap.Field{
				zap.String("method", v.Method),
				zap.String("path", v.URIPath),
				zap.Int("status", v.Status),
				zap.Duration("latency", v.Latency),
				zap.String("request_id", v.RequestID),
			}
			if v.Error != nil && v.Status >= http.StatusInternalServerError {
				log.Error("http request", append(fields, zap.Error(v.Error))...)
				return nil
			}
			log.Info("http request", fields...)
			return nil
		},
	}))
	e.Use(echomw.RecoverWithConfig(echomw.RecoverConfig{
		LogErrorFunc: func(c echo.Context, err error, stack []byte) error {
			log.Error("panic recovered",
				zap.String("method", c.Request().Method),
				zap.String("path", c.Request().URL.Path),
				zap.String("request_id", c.Response().Header().Get(echo.HeaderXRequestID)),
				zap.Error(err),
				zap.ByteString("stack", stack),
			)
			return err
		},
	}))

	secureCfg := echomw.SecureConfig{
		ContentTypeNosniff: "nosniff",
		ReferrerPolicy:     "strict-origin-when-cross-origin",
	}
	if cfg.IsProduction() {
		secureCfg.HSTSMaxAge = 31536000
		secureCfg.HSTSExcludeSubdomains = true
	}
	e.Use(echomw.SecureWithConfig(secureCfg))

	if cfg.BodyLimit != "" {
		e.Use(echomw.BodyLimit(cfg.BodyLimit))
	}

	allowCredentials := len(cfg.CORSAllowOrigins) > 0
	for _, o := range cfg.CORSAllowOrigins {
		if strings.TrimSpace(o) == "*" {
			allowCredentials = false
			break
		}
	}
	e.Use(echomw.CORSWithConfig(echomw.CORSConfig{
		AllowOrigins:     cfg.CORSAllowOrigins,
		AllowCredentials: allowCredentials,
		AllowMethods:     []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodOptions},
		AllowHeaders:     []string{echo.HeaderAccept, echo.HeaderAuthorization, echo.HeaderContentType, echo.HeaderXRequestID, "Idempotency-Key", "If-Match"},
		ExposeHeaders:    []string{echo.HeaderXRequestID, "ETag", "Location", "Link", "Retry-After", "X-RateLimit-Limit", "Idempotency-Replayed"},
	}))

	// Edge IP ceiling (4x per-principal allowance so multiple authenticated users
	// behind a shared NAT IP do not throttle each other before hitting their own
	// post-JWT principal bucket, while unauthenticated floods are still capped).
	if cfg.RateLimitRPS > 0 {
		e.Use(NewRateLimiter(cfg.RateLimitRPS*4, cfg.RateLimitBurst*4, func(c echo.Context) bool {
			p := c.Request().URL.Path
			return p == "/healthz" || p == "/docs" || strings.HasPrefix(p, "/openapi")
		}))
	}

	// Stricter IP-scoped rate limit dedicated to local token issuance (when enabled).
	if cfg.AuthRateLimitRPS > 0 {
		e.Use(NewRateLimiter(cfg.AuthRateLimitRPS, cfg.AuthRateLimitBurst, func(c echo.Context) bool {
			return c.Request().URL.Path != "/api/v1/auth/token"
		}))
	}

	if cfg.RequestTimeout > 0 {
		e.Use(echomw.ContextTimeoutWithConfig(echomw.ContextTimeoutConfig{
			Timeout: cfg.RequestTimeout,
		}))
	}

	// OpenAPI 3.1 + modern Scalar docs UI (replaces legacy Swagger UI).
	humaCfg := huma.DefaultConfig("C3 API", "1.0.0")
	humaCfg.Info.Description = "Clean, idiomatic Go web architecture built with Echo v4, Huma v2 (OpenAPI 3.1 + Scalar), Clerk / Bearer JWT auth, pgx/v5 + sqlc, and Uber Zap. Paste a Clerk session JWT (or local dev JWT from POST /api/v1/auth/token when AUTH_PROVIDER=local) into Scalar's bearerAuth box."
	humaCfg.OpenAPIPath = "/openapi"
	humaCfg.DocsPath = "/docs"
	humaCfg.DocsRenderer = huma.DocsRendererScalar
	humaCfg.DocsRendererConfig = map[string]any{
		"theme":    "kepler",
		"darkMode": true,
	}
	humaCfg.Components.SecuritySchemes = map[string]*huma.SecurityScheme{
		auth.BearerSchemeName: {
			Type:         "http",
			Scheme:       "bearer",
			BearerFormat: "JWT",
			Description:  "Clerk session JWT (AUTH_PROVIDER=clerk) or local dev JWT from POST /api/v1/auth/token (AUTH_PROVIDER=local). Paste only the raw token in Scalar.",
		},
	}

	api := humaecho.NewV4(e, humaCfg)

	huma.Register(api, huma.Operation{
		OperationID: "health-check",
		Method:      http.MethodGet,
		Path:        "/healthz",
		Summary:     "Health check",
		Description: "Returns service readiness status.",
		Tags:        []string{"System"},
	}, func(_ context.Context, _ *struct{}) (*healthOutput, error) {
		resp := &healthOutput{}
		resp.Body.Status = "ok"
		return resp, nil
	})

	return &Server{
		echo: e,
		api:  api,
		cfg:  cfg,
		log:  log,
	}
}

// API returns the Huma v2 API instance for registering typed, OpenAPI-documented routes.
func (s *Server) API() huma.API {
	return s.api
}

// Echo exposes the underlying *echo.Echo when lower-level Echo hooks are needed.
func (s *Server) Echo() *echo.Echo {
	return s.echo
}

// Handler satisfies http.Handler compatibility (ideal for httptest).
func (s *Server) Handler() http.Handler {
	return s.echo
}

// Run listens on cfg.ListenAddr() and shuts down gracefully when ctx is canceled.
func (s *Server) Run(ctx context.Context) error {
	ln, err := net.Listen("tcp", s.cfg.ListenAddr())
	if err != nil {
		return err
	}
	return s.Serve(ctx, ln)
}

// Serve runs the HTTP server on an existing net.Listener with graceful shutdown.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	srv := &http.Server{
		Addr:         ln.Addr().String(),
		Handler:      s.echo,
		ReadTimeout:  s.cfg.ReadTimeout,
		WriteTimeout: s.cfg.WriteTimeout,
		IdleTimeout:  s.cfg.IdleTimeout,
	}

	errCh := make(chan error, 1)
	go func() {
		s.log.Info("http server listening",
			zap.String("addr", ln.Addr().String()),
			zap.String("docs", "/docs"),
			zap.String("openapi", "/openapi.json"),
		)
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
			return
		}
		errCh <- nil
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		s.log.Info("http server shutting down")
		shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.cfg.ShutdownTimeout)
		defer cancel()

		if err := srv.Shutdown(shutdownCtx); err != nil {
			return err
		}
		return <-errCh
	}
}
