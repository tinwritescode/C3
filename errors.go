package c3

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
)

// HTTPError is the single, structured error type used across the transport seam.
// Handlers return errors instead of writing error responses inline, ensuring DRY
// formatting and uniform status-code mapping.
type HTTPError struct {
	Status  int    // HTTP status code (e.g., 400, 404, 500)
	Code    string // Stable machine-readable error code (e.g., "not_found")
	Message string // Safe, human-readable message returned to clients
	Details any    // Optional structured field errors or metadata
	Err     error  // Underlying cause for server-side logging (never serialized)
}

func (e *HTTPError) Error() string {
	if e.Err != nil {
		return fmt.Sprintf("%s (%d): %s: %v", e.Code, e.Status, e.Message, e.Err)
	}
	return fmt.Sprintf("%s (%d): %s", e.Code, e.Status, e.Message)
}

func (e *HTTPError) Unwrap() error {
	return e.Err
}

// WithCause attaches an internal cause for structured server logs without
// exposing internal implementation details to API consumers.
func (e *HTTPError) WithCause(err error) *HTTPError {
	clone := *e
	clone.Err = err
	return &clone
}

// WithDetails attaches safe structured details (such as validation errors).
func (e *HTTPError) WithDetails(details any) *HTTPError {
	clone := *e
	clone.Details = details
	return &clone
}

// NewError builds a custom HTTPError.
func NewError(status int, code, message string) *HTTPError {
	return &HTTPError{
		Status:  status,
		Code:    code,
		Message: message,
	}
}

// Common HTTP error constructors to keep handlers concise and consistent.

func ErrBadRequest(message string) *HTTPError {
	return NewError(http.StatusBadRequest, "bad_request", message)
}

func ErrValidation(message string, details any) *HTTPError {
	return NewError(http.StatusUnprocessableEntity, "validation_failed", message).WithDetails(details)
}

func ErrUnauthorized(message string) *HTTPError {
	return NewError(http.StatusUnauthorized, "unauthorized", message)
}

func ErrForbidden(message string) *HTTPError {
	return NewError(http.StatusForbidden, "forbidden", message)
}

func ErrNotFound(message string) *HTTPError {
	return NewError(http.StatusNotFound, "not_found", message)
}

func ErrMethodNotAllowed(message string) *HTTPError {
	return NewError(http.StatusMethodNotAllowed, "method_not_allowed", message)
}

func ErrConflict(message string) *HTTPError {
	return NewError(http.StatusConflict, "conflict", message)
}

func ErrInternal(cause error) *HTTPError {
	return NewError(http.StatusInternalServerError, "internal_error", "internal server error").WithCause(cause)
}

// ErrorResponse is the wire format emitted by DefaultErrorHandler.
type ErrorResponse struct {
	Error ErrorBody `json:"error"`
}

// ErrorBody holds the client-visible error fields.
type ErrorBody struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	Details   any    `json:"details,omitempty"`
	RequestID string `json:"request_id,omitempty"`
}

// ErrorHandler translates an error returned by any handler or middleware into
// an HTTP response.
type ErrorHandler func(c *Context, err error)

// DefaultErrorHandler is the single source of truth for HTTP error rendering.
// Known *HTTPError values preserve their status and message; all unknown errors
// are logged internally and rendered as safe 500 responses.
func DefaultErrorHandler(c *Context, err error) {
	if err == nil || c.Written() {
		return
	}

	var httpErr *HTTPError
	if !errors.As(err, &httpErr) {
		httpErr = ErrInternal(err)
	}

	if httpErr.Status >= http.StatusInternalServerError {
		c.Logger().ErrorContext(c.Context(), "request failed",
			slog.Int("status", httpErr.Status),
			slog.String("code", httpErr.Code),
			slog.String("method", c.Request().Method),
			slog.String("path", c.Request().URL.Path),
			slog.Any("error", err),
		)
	}

	payload := ErrorResponse{
		Error: ErrorBody{
			Code:      httpErr.Code,
			Message:   httpErr.Message,
			Details:   httpErr.Details,
			RequestID: c.Writer().Header().Get("X-Request-ID"),
		},
	}

	if writeErr := c.JSON(httpErr.Status, payload); writeErr != nil {
		c.Logger().ErrorContext(c.Context(), "failed to write error response", slog.Any("error", writeErr))
	}
}
