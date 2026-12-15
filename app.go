// Package c3 is a clean, idiomatic Go web framework designed to demonstrate
// Separation of Concerns (SoC), Layer Separation, and DRY principles.
package c3

import (
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/tinwritescode/C3/internal/router"
)

// App is the top-level HTTP application. It satisfies http.Handler so it
// integrates directly with net/http, httptest, and any stdlib-compatible tooling.
type App struct {
	router          *router.Router[HandlerFunc]
	middlewares     []Middleware
	errorHandler    ErrorHandler
	codec           Codec
	logger          *slog.Logger
	readTimeout     time.Duration
	writeTimeout    time.Duration
	idleTimeout     time.Duration
	shutdownTimeout time.Duration
}

// New constructs an App with sensible production defaults.
// Dependencies are injected via Option functions rather than package globals.
func New(opts ...Option) *App {
	app := &App{
		router:          router.New[HandlerFunc](),
		errorHandler:    DefaultErrorHandler,
		codec:           NewJSONCodec(),
		logger:          slog.Default(),
		readTimeout:     10 * time.Second,
		writeTimeout:    30 * time.Second,
		idleTimeout:     60 * time.Second,
		shutdownTimeout: 10 * time.Second,
	}

	for _, opt := range opts {
		if opt != nil {
			opt(app)
		}
	}

	return app
}

// Use registers global middleware that wraps every incoming request, including
// 404 and 405 responses, ensuring uniform logging, recovery, and tracing.
func (a *App) Use(middlewares ...Middleware) {
	a.middlewares = append(a.middlewares, middlewares...)
}

// Group creates a route group sharing a URL prefix and optional middleware.
func (a *App) Group(prefix string, middlewares ...Middleware) *Group {
	return &Group{
		app:         a,
		prefix:      joinPaths("", prefix),
		middlewares: append([]Middleware(nil), middlewares...),
	}
}

// Handle registers a handler for an HTTP method and path pattern.
func (a *App) Handle(method, pattern string, handler HandlerFunc, middlewares ...Middleware) {
	if handler == nil {
		panic(fmt.Sprintf("c3: nil handler for %s %s", method, pattern))
	}
	a.router.Add(method, pattern, Chain(handler, middlewares...))
}

func (a *App) GET(pattern string, handler HandlerFunc, mw ...Middleware) {
	a.Handle(http.MethodGet, pattern, handler, mw...)
}

func (a *App) POST(pattern string, handler HandlerFunc, mw ...Middleware) {
	a.Handle(http.MethodPost, pattern, handler, mw...)
}

func (a *App) PUT(pattern string, handler HandlerFunc, mw ...Middleware) {
	a.Handle(http.MethodPut, pattern, handler, mw...)
}

func (a *App) PATCH(pattern string, handler HandlerFunc, mw ...Middleware) {
	a.Handle(http.MethodPatch, pattern, handler, mw...)
}

func (a *App) DELETE(pattern string, handler HandlerFunc, mw ...Middleware) {
	a.Handle(http.MethodDelete, pattern, handler, mw...)
}

// ServeHTTP implements http.Handler.
func (a *App) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ctx := newContext(w, r, a.codec, a.logger, a.errorHandler)

	dispatch := func(c *Context) error {
		match := a.router.Match(c.Request().Method, c.Request().URL.Path)
		if match.Found {
			c.params = match.Params
			return match.Handler(c)
		}
		if len(match.AllowedMethods) > 0 {
			c.SetHeader("Allow", strings.Join(match.AllowedMethods, ", "))
			return ErrMethodNotAllowed(fmt.Sprintf("method %s is not allowed for %s", c.Request().Method, c.Request().URL.Path))
		}
		return ErrNotFound(fmt.Sprintf("route %s %s not found", c.Request().Method, c.Request().URL.Path))
	}

	pipeline := Chain(dispatch, a.middlewares...)
	if err := pipeline(ctx); err != nil {
		ctx.Error(err)
	}
}
