package httpserver

import (
	"math"
	"net/http"
	"strconv"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/labstack/echo/v4"
	echomw "github.com/labstack/echo/v4/middleware"
	"golang.org/x/time/rate"

	"github.com/tinwritescode/C3/internal/platform/auth"
)

// NewRateLimiter builds an Echo IP-scoped rate-limiting middleware backed by
// golang.org/x/time/rate. It keys strictly on c.RealIP() so unauthenticated
// callers cannot bypass limits by forging Authorization headers.
// Evaluated responses emit X-RateLimit-Limit; 429 responses (RFC 6585 §4)
// include Retry-After (RFC 9110 §10.2.3) as RFC 9457 Problem Details.
func NewRateLimiter(rps float64, burst int, skipper echomw.Skipper) echo.MiddlewareFunc {
	if rps <= 0 {
		return func(next echo.HandlerFunc) echo.HandlerFunc { return next }
	}
	if burst < 1 {
		burst = int(math.Max(1, math.Ceil(rps)))
	}
	retryAfter := int(math.Max(1, math.Ceil(1/rps)))
	limitHeader := strconv.Itoa(burst)

	store := echomw.NewRateLimiterMemoryStoreWithConfig(echomw.RateLimiterMemoryStoreConfig{
		Rate:      rate.Limit(rps),
		Burst:     burst,
		ExpiresIn: 3 * time.Minute,
	})

	return echomw.RateLimiterWithConfig(echomw.RateLimiterConfig{
		Skipper: skipper,
		Store:   store,
		BeforeFunc: func(c echo.Context) {
			c.Response().Header().Set("X-RateLimit-Limit", limitHeader)
		},
		IdentifierExtractor: func(c echo.Context) (string, error) {
			return c.RealIP(), nil
		},
		DenyHandler: func(c echo.Context, _ string, _ error) error {
			c.Response().Header().Set("Retry-After", strconv.Itoa(retryAfter))
			return echo.NewHTTPError(http.StatusTooManyRequests, "rate limit exceeded; retry shortly")
		},
	})
}

// NewPrincipalRateLimiter returns a post-authentication Huma middleware backed
// by Echo's RateLimiterMemoryStore (with periodic idle cleanup) keyed strictly
// on verified auth.Principal.UserID. Multiple JWTs belonging to the same user
// share one bucket, while distinct users behind a shared NAT IP do not throttle
// each other.
func NewPrincipalRateLimiter(api huma.API, rps float64, burst int) func(ctx huma.Context, next func(huma.Context)) {
	if rps <= 0 {
		return func(ctx huma.Context, next func(huma.Context)) { next(ctx) }
	}
	if burst < 1 {
		burst = int(math.Max(1, math.Ceil(rps)))
	}
	retryAfter := strconv.Itoa(int(math.Max(1, math.Ceil(1/rps))))
	limitHeader := strconv.Itoa(burst)

	store := echomw.NewRateLimiterMemoryStoreWithConfig(echomw.RateLimiterMemoryStoreConfig{
		Rate:      rate.Limit(rps),
		Burst:     burst,
		ExpiresIn: 5 * time.Minute,
	})

	return func(ctx huma.Context, next func(huma.Context)) {
		principal, ok := auth.PrincipalFromContext(ctx.Context())
		if !ok || principal.UserID == "" {
			next(ctx)
			return
		}

		allowed, err := store.Allow(principal.UserID)
		ctx.SetHeader("X-RateLimit-Limit", limitHeader)
		if err != nil || !allowed {
			ctx.SetHeader("Retry-After", retryAfter)
			_ = huma.WriteErr(api, ctx, http.StatusTooManyRequests, "rate limit exceeded; retry shortly")
			return
		}
		next(ctx)
	}
}
