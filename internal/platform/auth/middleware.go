package auth

import (
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humaecho"
	"github.com/golang-jwt/jwt/v5"
	echojwt "github.com/labstack/echo-jwt/v4"
	"github.com/labstack/echo/v4"
)

const echoUserContextKey = "user"

// NewEchoJWTMiddleware configures github.com/labstack/echo-jwt/v4 to validate
// Authorization: Bearer <token> headers using TokenManager and attach the verified
// Principal to the request's standard context.Context.
func NewEchoJWTMiddleware(tm *TokenManager) echo.MiddlewareFunc {
	return echojwt.WithConfig(echojwt.Config{
		ContextKey:    echoUserContextKey,
		SigningKey:    tm.SigningKey(),
		SigningMethod: jwt.SigningMethodHS256.Alg(),
		NewClaimsFunc: func(_ echo.Context) jwt.Claims {
			return &Claims{}
		},
		ParseTokenFunc: func(_ echo.Context, rawToken string) (any, error) {
			return tm.Parse(rawToken)
		},
		SuccessHandler: func(c echo.Context) {
			claims, ok := c.Get(echoUserContextKey).(*Claims)
			if !ok || claims == nil {
				return
			}
			ctx := ContextWithPrincipal(c.Request().Context(), Principal{
				UserID: claims.Subject,
				Role:   claims.Role,
			})
			c.SetRequest(c.Request().WithContext(ctx))
		},
		ErrorHandler: func(c echo.Context, _ error) error {
			c.Response().Header().Set("WWW-Authenticate", `Bearer realm="c3-api"`)
			return echo.NewHTTPError(http.StatusUnauthorized, "missing or invalid bearer token")
		},
	})
}

// RequireBearerAuth creates a Huma v2 route group that serves as the SINGLE SOURCE
// OF TRUTH (DRY) for JWT authentication on protected endpoints:
//   - Automatically annotates every registered operation with OpenAPI 3.1
//     `security: [{"bearerAuth": []}]` so Scalar /docs displays the lock icon
//     and attaches the Bearer token on Try-It-Out requests.
//   - Enforces github.com/labstack/echo-jwt/v4 on every incoming request, returning
//     RFC 9457 Problem Details 401 on missing/invalid/expired tokens and propagating
//     the authenticated Principal into ctx for handlers.
func RequireBearerAuth(api huma.API, tm *TokenManager, prefixes ...string) *huma.Group {
	group := huma.NewGroup(api, prefixes...)

	group.UseSimpleModifier(func(op *huma.Operation) {
		op.Security = append(op.Security, map[string][]string{
			BearerSchemeName: {},
		})
	})

	echoMW := NewEchoJWTMiddleware(tm)
	group.UseMiddleware(func(ctx huma.Context, next func(huma.Context)) {
		ec := humaecho.UnwrapV4(ctx)

		authorized := false
		handler := echoMW(func(_ echo.Context) error {
			authorized = true
			return nil
		})
		if err := handler(ec); err != nil || !authorized {
			ctx.SetHeader("WWW-Authenticate", `Bearer realm="c3-api"`)
			_ = huma.WriteErr(api, ctx, http.StatusUnauthorized, "missing or invalid bearer token")
			return
		}

		if principal, ok := PrincipalFromContext(ec.Request().Context()); ok {
			ctx = huma.WithValue(ctx, principalContextKey{}, principal)
		}
		next(ctx)
	})

	return group
}
