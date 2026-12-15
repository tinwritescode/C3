package c3

import (
	"context"
	"log/slog"
	"net/http"
)

// Context is a request-scoped transport helper. It provides ergonomic access to
// path parameters, query parameters, decoding, and responses while still keeping
// standard net/http primitives directly accessible.
type Context struct {
	writer       *responseWriter
	req          *http.Request
	params       map[string]string
	codec        Codec
	logger       *slog.Logger
	errorHandler ErrorHandler
}

func newContext(w http.ResponseWriter, r *http.Request, codec Codec, logger *slog.Logger, errorHandler ErrorHandler) *Context {
	return &Context{
		writer:       &responseWriter{ResponseWriter: w, status: http.StatusOK},
		req:          r,
		codec:        codec,
		logger:       logger,
		errorHandler: errorHandler,
	}
}

// Request returns the underlying *http.Request.
func (c *Context) Request() *http.Request {
	return c.req
}

// Writer returns the status-tracking http.ResponseWriter.
func (c *Context) Writer() http.ResponseWriter {
	return c.writer
}

// Context returns the request's standard context.Context for cancellation,
// deadlines, and request-scoped values.
func (c *Context) Context() context.Context {
	return c.req.Context()
}

// WithContext replaces the request's context.Context (e.g., inside middleware).
func (c *Context) WithContext(ctx context.Context) {
	c.req = c.req.WithContext(ctx)
}

// Logger returns the logger attached to the application.
func (c *Context) Logger() *slog.Logger {
	return c.logger
}

// Param returns a named URL path parameter (e.g., ":id") or "" if absent.
func (c *Context) Param(name string) string {
	if c.params == nil {
		return ""
	}
	return c.params[name]
}

// Query returns a URL query string parameter or "" if absent.
func (c *Context) Query(name string) string {
	return c.req.URL.Query().Get(name)
}

// QueryDefault returns a URL query parameter or fallback when empty.
func (c *Context) QueryDefault(name, fallback string) string {
	if v := c.Query(name); v != "" {
		return v
	}
	return fallback
}

// Header reads a request header value.
func (c *Context) Header(name string) string {
	return c.req.Header.Get(name)
}

// SetHeader sets a response header value.
func (c *Context) SetHeader(key, value string) {
	c.writer.Header().Set(key, value)
}

// Bind decodes and validates the request body into dst using the configured Codec.
func (c *Context) Bind(dst any) error {
	return c.codec.Decode(c.writer, c.req, dst)
}

// JSON encodes v as JSON with the given HTTP status code.
func (c *Context) JSON(status int, v any) error {
	return c.codec.Encode(c.writer, status, v)
}

// Text writes a UTF-8 plain text response.
func (c *Context) Text(status int, body string) error {
	c.writer.Header().Set("Content-Type", "text/plain; charset=utf-8")
	c.writer.WriteHeader(status)
	_, err := c.writer.Write([]byte(body))
	return err
}

// NoContent sends an HTTP 204 No Content response.
func (c *Context) NoContent() error {
	c.writer.WriteHeader(http.StatusNoContent)
	return nil
}

// Status returns the HTTP status code written to the response (default 200).
func (c *Context) Status() int {
	return c.writer.status
}

// Written reports whether response headers have already been sent.
func (c *Context) Written() bool {
	return c.writer.written
}

// Error invokes the application's centralized ErrorHandler.
// Middleware such as Logger can call c.Error(err) after next(c) so the HTTP
// status is finalized before logging. Calling it on an already-written response
// is a safe no-op.
func (c *Context) Error(err error) {
	if err == nil || c.errorHandler == nil {
		return
	}
	c.errorHandler(c, err)
}

// responseWriter wraps http.ResponseWriter to capture the written HTTP status
// code for observability middleware while preserving http.Flusher compatibility.
type responseWriter struct {
	http.ResponseWriter
	status  int
	written bool
}

func (rw *responseWriter) WriteHeader(code int) {
	if rw.written {
		return
	}
	rw.status = code
	rw.written = true
	rw.ResponseWriter.WriteHeader(code)
}

func (rw *responseWriter) Write(b []byte) (int, error) {
	if !rw.written {
		rw.WriteHeader(http.StatusOK)
	}
	return rw.ResponseWriter.Write(b)
}

// Unwrap allows http.ResponseController to access underlying interfaces
// (such as http.Flusher or http.Hijacker) transparently.
func (rw *responseWriter) Unwrap() http.ResponseWriter {
	return rw.ResponseWriter
}
