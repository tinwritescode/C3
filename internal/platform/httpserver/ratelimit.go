package httpserver

import (
	"math"
	"net/http"
	"strconv"
	"time"

	"github.com/labstack/echo/v4"
	echomw "github.com/labstack/echo/v4/middleware"
	"golang.org/x/time/rate"
)

// NewRateLimiter builds an Echo rate-limiting middleware backed by golang.org/x/time/rate.
// When exceeded, it sets a Retry-After header and returns 429 Too Many Requests
// (serialized as RFC 9457 Problem Details by NewErrorHandler).
func NewRateLimiter(rps float64, burst int, skipper echomw.Skipper) echo.MiddlewareFunc {
	if burst < 1 {
		burst = int(math.Max(1, math.Ceil(rps)))
	}
	retryAfter := int(math.Max(1, math.Ceil(1/rps)))

	store := echomw.NewRateLimiterMemoryStoreWithConfig(echomw.RateLimiterMemoryStoreConfig{
		Rate:      rate.Limit(rps),
		Burst:     burst,
		ExpiresIn: 3 * time.Minute,
	})

	return echomw.RateLimiterWithConfig(echomw.RateLimiterConfig{
		Skipper: skipper,
		Store:   store,
		IdentifierExtractor: func(c echo.Context) (string, error) {
			return c.RealIP(), nil
		},
		DenyHandler: func(c echo.Context, _ string, _ error) error {
			c.Response().Header().Set("Retry-After", strconv.Itoa(retryAfter))
			return echo.NewHTTPError(http.StatusTooManyRequests, "rate limit exceeded; retry shortly")
		},
	})
}
