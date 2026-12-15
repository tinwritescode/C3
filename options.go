package c3

import (
	"log/slog"
	"time"
)

// Option configures an App via the Functional Options pattern.
// This keeps New() signatures stable while making every dependency explicit.
type Option func(*App)

// WithLogger injects a structured logger into the application.
func WithLogger(logger *slog.Logger) Option {
	return func(a *App) {
		if logger != nil {
			a.logger = logger
		}
	}
}

// WithErrorHandler overrides the centralized error-to-HTTP renderer.
func WithErrorHandler(handler ErrorHandler) Option {
	return func(a *App) {
		if handler != nil {
			a.errorHandler = handler
		}
	}
}

// WithCodec overrides the request/response serialization codec.
func WithCodec(codec Codec) Option {
	return func(a *App) {
		if codec != nil {
			a.codec = codec
		}
	}
}

// WithServerTimeouts configures HTTP server read, write, and idle timeouts.
func WithServerTimeouts(read, write, idle time.Duration) Option {
	return func(a *App) {
		if read > 0 {
			a.readTimeout = read
		}
		if write > 0 {
			a.writeTimeout = write
		}
		if idle > 0 {
			a.idleTimeout = idle
		}
	}
}

// WithShutdownTimeout configures how long graceful shutdown waits for in-flight requests.
func WithShutdownTimeout(d time.Duration) Option {
	return func(a *App) {
		if d > 0 {
			a.shutdownTimeout = d
		}
	}
}
