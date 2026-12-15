package httpserver

import (
	"net/http"

	"github.com/labstack/echo/v4"
)

// BindAndValidate is a single DRY helper that binds a request payload via Echo
// and validates it via go-playground/validator. Handlers call one line instead
// of repeating bind + validate boilerplate.
func BindAndValidate[T any](c echo.Context) (T, error) {
	var req T
	if err := c.Bind(&req); err != nil {
		return req, NewAPIError(http.StatusBadRequest, "bad_request", "invalid request payload")
	}
	if err := c.Validate(&req); err != nil {
		return req, err
	}
	return req, nil
}
