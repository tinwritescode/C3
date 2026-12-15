package middleware

import (
	"net/http"
	"strings"

	"github.com/tinwritescode/C3"
)

// CORSConfig configures Cross-Origin Resource Sharing headers.
type CORSConfig struct {
	AllowOrigins []string
	AllowMethods []string
	AllowHeaders []string
}

// DefaultCORSConfig returns permissive defaults suitable for local development.
// Production services should specify explicit AllowOrigins.
func DefaultCORSConfig() CORSConfig {
	return CORSConfig{
		AllowOrigins: []string{"*"},
		AllowMethods: []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodOptions},
		AllowHeaders: []string{"Accept", "Authorization", "Content-Type", requestIDHeader},
	}
}

// CORS attaches CORS response headers and short-circuits OPTIONS preflight requests.
func CORS(cfg CORSConfig) c3.Middleware {
	if len(cfg.AllowOrigins) == 0 {
		cfg.AllowOrigins = DefaultCORSConfig().AllowOrigins
	}
	if len(cfg.AllowMethods) == 0 {
		cfg.AllowMethods = DefaultCORSConfig().AllowMethods
	}
	if len(cfg.AllowHeaders) == 0 {
		cfg.AllowHeaders = DefaultCORSConfig().AllowHeaders
	}

	methodsHeader := strings.Join(cfg.AllowMethods, ", ")
	headersHeader := strings.Join(cfg.AllowHeaders, ", ")

	return func(next c3.HandlerFunc) c3.HandlerFunc {
		return func(c *c3.Context) error {
			origin := c.Header("Origin")
			if allowed := matchOrigin(origin, cfg.AllowOrigins); allowed != "" {
				c.SetHeader("Access-Control-Allow-Origin", allowed)
				if allowed != "*" {
					c.SetHeader("Vary", "Origin")
				}
				c.SetHeader("Access-Control-Allow-Methods", methodsHeader)
				c.SetHeader("Access-Control-Allow-Headers", headersHeader)
			}

			if c.Request().Method == http.MethodOptions {
				return c.NoContent()
			}
			return next(c)
		}
	}
}

func matchOrigin(origin string, allowed []string) string {
	for _, a := range allowed {
		if a == "*" {
			return "*"
		}
		if origin != "" && a == origin {
			return origin
		}
	}
	return ""
}
