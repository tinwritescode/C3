package middleware

import (
	"log/slog"
	"time"

	"github.com/tinwritescode/C3"
)

// Logger emits one structured access log line per request with method, path,
// finalized HTTP status, duration, and request ID.
func Logger() c3.Middleware {
	return func(next c3.HandlerFunc) c3.HandlerFunc {
		return func(c *c3.Context) error {
			start := time.Now()
			if err := next(c); err != nil {
				// Finalize error response first so c.Status() reflects the real HTTP status.
				c.Error(err)
			}

			c.Logger().InfoContext(c.Context(), "http request",
				slog.String("method", c.Request().Method),
				slog.String("path", c.Request().URL.Path),
				slog.Int("status", c.Status()),
				slog.Int64("duration_ms", time.Since(start).Milliseconds()),
				slog.String("request_id", GetRequestID(c.Context())),
			)
			return nil
		}
	}
}
