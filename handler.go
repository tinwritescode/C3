package c3

// HandlerFunc handles an HTTP request and returns an error instead of forcing
// every handler to manually serialize error responses.
type HandlerFunc func(c *Context) error

// Middleware wraps a HandlerFunc to add cross-cutting behavior (logging,
// recovery, request IDs, auth, timeouts) without duplicating code in handlers.
type Middleware func(next HandlerFunc) HandlerFunc

// Chain composes middlewares around a final handler in registration order:
// Chain(h, m1, m2) executes m1 -> m2 -> h.
func Chain(final HandlerFunc, middlewares ...Middleware) HandlerFunc {
	wrapped := final
	for i := len(middlewares) - 1; i >= 0; i-- {
		if middlewares[i] != nil {
			wrapped = middlewares[i](wrapped)
		}
	}
	return wrapped
}
