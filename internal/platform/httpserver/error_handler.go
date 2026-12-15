package httpserver

import (
	"errors"
	"net/http"

	"github.com/labstack/echo/v4"
	"go.uber.org/zap"

	"github.com/tinwritescode/C3/internal/platform/validator"
)

// ErrorResponse is the single JSON error wire format emitted across all endpoints.
type ErrorResponse struct {
	Error ErrorBody `json:"error"`
}

// ErrorBody holds client-safe error details.
type ErrorBody struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	Details   any    `json:"details,omitempty"`
	RequestID string `json:"request_id,omitempty"`
}

// APIError is an explicit HTTP-layer error returned by transport handlers when
// translating domain errors (e.g., ErrNotFound -> 404).
type APIError struct {
	Status  int
	Code    string
	Message string
	Details any
	Err     error
}

func (e *APIError) Error() string {
	if e.Err != nil {
		return e.Err.Error()
	}
	return e.Message
}

func (e *APIError) Unwrap() error {
	return e.Err
}

// NewAPIError constructs an APIError for transport-layer error mapping.
func NewAPIError(status int, code, message string) *APIError {
	return &APIError{
		Status:  status,
		Code:    code,
		Message: message,
	}
}

// NewErrorHandler returns Echo's centralized HTTPErrorHandler (DRY).
// Handlers simply return errors; this single function formats validation errors,
// Echo HTTP errors, APIErrors, and masks unexpected 5xx errors safely.
func NewErrorHandler(log *zap.Logger) echo.HTTPErrorHandler {
	return func(err error, c echo.Context) {
		if err == nil || c.Response().Committed {
			return
		}

		reqID := c.Response().Header().Get(echo.HeaderXRequestID)
		status := http.StatusInternalServerError
		body := ErrorBody{
			Code:      "internal_error",
			Message:   "internal server error",
			RequestID: reqID,
		}

		var apiErr *APIError
		var echoErr *echo.HTTPError

		switch {
		case errors.As(err, &apiErr):
			status = apiErr.Status
			body.Code = apiErr.Code
			body.Message = apiErr.Message
			body.Details = apiErr.Details

		case errors.As(err, &echoErr):
			status = echoErr.Code
			body.Code = statusCodeSlug(status)
			if msg, ok := echoErr.Message.(string); ok {
				body.Message = msg
			} else {
				body.Message = http.StatusText(status)
			}

		default:
			if fields, ok := validator.FormatErrors(err); ok {
				status = http.StatusUnprocessableEntity
				body.Code = "validation_failed"
				body.Message = "request validation failed"
				body.Details = fields
			}
		}

		if status >= http.StatusInternalServerError {
			log.Error("unhandled request error",
				zap.Int("status", status),
				zap.String("method", c.Request().Method),
				zap.String("path", c.Request().URL.Path),
				zap.String("request_id", reqID),
				zap.Error(err),
			)
		}

		if c.Request().Method == http.MethodHead {
			_ = c.NoContent(status)
			return
		}
		if writeErr := c.JSON(status, ErrorResponse{Error: body}); writeErr != nil {
			log.Error("failed writing error response", zap.Error(writeErr))
		}
	}
}

func statusCodeSlug(status int) string {
	switch status {
	case http.StatusBadRequest:
		return "bad_request"
	case http.StatusUnauthorized:
		return "unauthorized"
	case http.StatusForbidden:
		return "forbidden"
	case http.StatusNotFound:
		return "not_found"
	case http.StatusMethodNotAllowed:
		return "method_not_allowed"
	case http.StatusConflict:
		return "conflict"
	case http.StatusRequestEntityTooLarge:
		return "payload_too_large"
	case http.StatusUnprocessableEntity:
		return "validation_failed"
	case http.StatusTooManyRequests:
		return "too_many_requests"
	default:
		if status >= 500 {
			return "internal_error"
		}
		return "request_error"
	}
}
