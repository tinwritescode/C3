// Package middleware provides composable, cross-cutting HTTP middlewares for C3.
// Putting cross-cutting behavior here keeps transport handlers focused strictly
// on request parsing and service delegation (SoC + DRY).
package middleware

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"strings"

	"github.com/tinwritescode/C3"
)

const requestIDHeader = "X-Request-ID"

// Unexported struct key prevents collisions across packages in context.Context.
type requestIDKey struct{}

// RequestID ensures every request carries a trace identifier in both
// context.Context and the X-Request-ID response header.
func RequestID() c3.Middleware {
	return func(next c3.HandlerFunc) c3.HandlerFunc {
		return func(c *c3.Context) error {
			id := strings.TrimSpace(c.Header(requestIDHeader))
			if id == "" {
				id = generateID()
			}
			c.SetHeader(requestIDHeader, id)
			c.WithContext(context.WithValue(c.Context(), requestIDKey{}, id))
			return next(c)
		}
	}
}

// GetRequestID extracts the request ID stored by RequestID middleware.
func GetRequestID(ctx context.Context) string {
	id, _ := ctx.Value(requestIDKey{}).(string)
	return id
}

func generateID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "req-fallback"
	}
	return hex.EncodeToString(b[:])
}
