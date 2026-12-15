package middleware

import (
	"context"
	"time"

	"github.com/tinwritescode/C3"
)

// Timeout attaches a deadline to the request's context.Context so downstream
// repositories and outbound calls cancel cleanly when time runs out.
func Timeout(d time.Duration) c3.Middleware {
	return func(next c3.HandlerFunc) c3.HandlerFunc {
		return func(c *c3.Context) error {
			if d <= 0 {
				return next(c)
			}
			ctx, cancel := context.WithTimeout(c.Context(), d)
			defer cancel()

			c.WithContext(ctx)
			return next(c)
		}
	}
}
