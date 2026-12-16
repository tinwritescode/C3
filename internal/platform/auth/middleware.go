package auth

import (
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humaecho"
	echojwt "github.com/labstack/echo-jwt/v4"
	"github.com/labstack/echo/v4"
)

const (
	echoUserContextKey    = "user"
	wwwAuthenticateHeader = `Bearer realm="c3-api"`
	unauthorizedDetail    = "missing or invalid bearer token"
)

// NewEchoJWTMiddleware configures github.com/labstack/echo-jwt/v4 to validate
// Authorization: Bearer <token> headers using Verifier.Verify and attach the
// verified Principal to the request's standard context.Context.
func NewEchoJWTMiddleware(verifier Verifier) echo.MiddlewareFunc {
	return echojwt.WithConfig(echojwt.Config{
		ContextKey: echoUserContextKey,
		ParseTokenFunc: func(c echo.Context, rawToken string) (any, error) {
			return verifier.Verify(c.Request().Context(), rawToken)
		},
		SuccessHandler: func(c echo.Context) {
			principal, ok := c.Get(echoUserContextKey).(Principal)
			if !ok || principal.UserID == "" {
				return
			}
			ctx := ContextWithPrincipal(c.Request().Context(), principal)
			c.SetRequest(c.Request().WithContext(ctx))
		},
		ErrorHandler: func(c echo.Context, _ error) error {
			c.Response().Header().Set("WWW-Authenticate", wwwAuthenticateHeader)
			return echo.NewHTTPError(http.StatusUnauthorized, unauthorizedDetail)
		},
	})
}

// RequireBearerAuth creates a Huma v2 route group that serves as the SINGLE SOURCE
// OF TRUTH (DRY) for JWT authentication on protected endpoints:
//   - Automatically annotates every registered operation with OpenAPI 3.1
//     `security: [{"bearerAuth": []}]` so Scalar /docs displays the lock icon
//     and attaches the Bearer token on Try-It-Out requests.
//   - Enforces github.com/labstack/echo-jwt/v4 on every incoming request using the
//     configured Verifier (Clerk or local HS256), returning RFC 9457 Problem Details
//     401 on missing/invalid/expired tokens and propagating Principal into ctx.
func RequireBearerAuth(api huma.API, verifier Verifier, prefixes ...string) *huma.Group {
	group := huma.NewGroup(api, prefixes...)

	group.UseSimpleModifier(func(op *huma.Operation) {
		op.Security = append(op.Security, map[string][]string{
			BearerSchemeName: {},
		})
	})

	echoMW := NewEchoJWTMiddleware(verifier)
	group.UseMiddleware(func(ctx huma.Context, next func(huma.Context)) {
		ec := humaecho.UnwrapV4(ctx)

		authorized := false
		handler := echoMW(func(_ echo.Context) error {
			authorized = true
			return nil
		})
		if err := handler(ec); err != nil || !authorized {
			ctx.SetHeader("WWW-Authenticate", wwwAuthenticateHeader)
			_ = huma.WriteErr(api, ctx, http.StatusUnauthorized, unauthorizedDetail)
			return
		}

		if principal, ok := PrincipalFromContext(ec.Request().Context()); ok {
			ctx = huma.WithValue(ctx, principalContextKey{}, principal)
		}
		next(ctx)
	})

	return group
}
