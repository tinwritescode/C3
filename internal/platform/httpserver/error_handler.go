package httpserver

import (
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/labstack/echo/v4"
	"go.uber.org/zap"
)

// InternalError logs an unexpected internal error with Zap and returns a safe
// RFC 9457 Problem Details 500 error so internal causes never leak to clients.
func InternalError(log *zap.Logger, err error) error {
	if log != nil && err != nil {
		log.Error("internal operation error", zap.Error(err))
	}
	return huma.Error500InternalServerError("internal server error")
}

// NewErrorHandler handles Echo-level errors outside Huma operations (such as
// unmatched 404 routes, 413 BodyLimit, or recovered panics) using RFC 9457
// Problem Details format consistent with Huma v2.
func NewErrorHandler(log *zap.Logger) echo.HTTPErrorHandler {
	if log == nil {
		log = zap.NewNop()
	}
	return func(err error, c echo.Context) {
		if err == nil || c.Response().Committed {
			return
		}

		status := http.StatusInternalServerError
		detail := "internal server error"

		var echoErr *echo.HTTPError
		if errors.As(err, &echoErr) {
			status = echoErr.Code
			if status < http.StatusInternalServerError {
				if msg, ok := echoErr.Message.(string); ok {
					detail = msg
				} else {
					detail = http.StatusText(status)
				}
			}
		}

		if status >= http.StatusInternalServerError {
			log.Error("unhandled http error",
				zap.Int("status", status),
				zap.String("method", c.Request().Method),
				zap.String("path", c.Request().URL.Path),
				zap.String("request_id", c.Response().Header().Get(echo.HeaderXRequestID)),
				zap.Error(err),
			)
		}

		if c.Request().Method == http.MethodHead {
			_ = c.NoContent(status)
			return
		}

		problem := huma.ErrorModel{
			Title:  http.StatusText(status),
			Status: status,
			Detail: detail,
		}
		c.Response().Header().Set(echo.HeaderContentType, "application/problem+json")
		if writeErr := c.JSON(status, problem); writeErr != nil {
			log.Error("failed writing problem response", zap.Error(writeErr))
		}
	}
}
