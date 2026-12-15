package middleware

import (
	"fmt"
	"log/slog"
	"runtime/debug"

	"github.com/tinwritescode/C3"
)

// Recover catches panics from downstream handlers and converts them into a
// structured 500 error so a single buggy handler never crashes the server.
func Recover() c3.Middleware {
	return func(next c3.HandlerFunc) c3.HandlerFunc {
		return func(c *c3.Context) (err error) {
			defer func() {
				if r := recover(); r != nil {
					c.Logger().ErrorContext(c.Context(), "panic recovered",
						slog.Any("panic", r),
						slog.String("request_id", GetRequestID(c.Context())),
						slog.String("stack", string(debug.Stack())),
					)
					err = c3.ErrInternal(fmt.Errorf("panic: %v", r))
				}
			}()
			return next(c)
		}
	}
}
