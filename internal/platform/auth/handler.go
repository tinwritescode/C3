package auth

import (
	"context"
	"crypto/subtle"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"go.uber.org/zap"
)

// DemoCredentials holds the optional dev/demo login credentials for POST /api/v1/auth/token.
type DemoCredentials struct {
	Username string
	Password string
}

type tokenInput struct {
	Body struct {
		Username string `json:"username" minLength:"1" required:"true" example:"demo" doc:"Account username (dev default: demo)"`
		Password string `json:"password" minLength:"1" required:"true" example:"demo1234" doc:"Account password (dev default: demo1234)"`
	}
}

type tokenOutput struct {
	CacheControl string `header:"Cache-Control" example:"no-store"`
	Pragma       string `header:"Pragma" example:"no-cache"`
	Body         struct {
		AccessToken string `json:"access_token" doc:"Signed HS256 JWT bearer token"`
		TokenType   string `json:"token_type" example:"Bearer" doc:"HTTP Authorization scheme"`
		ExpiresIn   int64  `json:"expires_in" example:"3600" doc:"Token lifetime in seconds"`
	}
}

type meOutput struct {
	Body Principal
}

// RegisterRoutes mounts both the local dev token issuer and GET /api/v1/auth/me.
// Used when AUTH_PROVIDER=local.
func RegisterRoutes(api huma.API, tm *TokenManager, creds DemoCredentials, log *zap.Logger) {
	RegisterLocalTokenRoute(api, tm, creds, log)
	RegisterMeRoute(api, tm)
}

// RegisterLocalTokenRoute mounts POST /api/v1/auth/token (public) for local dev/Scalar testing.
func RegisterLocalTokenRoute(api huma.API, tm *TokenManager, creds DemoCredentials, log *zap.Logger) {
	if log == nil {
		log = zap.NewNop()
	}

	publicGroup := huma.NewGroup(api, "/api/v1/auth")
	huma.Register(publicGroup, huma.Operation{
		OperationID: "issue-token",
		Method:      http.MethodPost,
		Path:        "/token",
		Summary:     "Issue local dev JWT access token",
		Description: "Authenticates local demo credentials and returns an HS256 Bearer JWT for local development and Scalar testing (not mounted when AUTH_PROVIDER=clerk).",
		Tags:        []string{"Auth"},
	}, func(_ context.Context, input *tokenInput) (*tokenOutput, error) {
		if creds.Username == "" || creds.Password == "" {
			return nil, huma.Error401Unauthorized("token issuance is disabled")
		}
		userMatch := subtle.ConstantTimeCompare([]byte(input.Body.Username), []byte(creds.Username)) == 1
		passMatch := subtle.ConstantTimeCompare([]byte(input.Body.Password), []byte(creds.Password)) == 1
		if !userMatch || !passMatch {
			return nil, huma.Error401Unauthorized("invalid username or password")
		}

		token, expiresIn, err := tm.Issue(input.Body.Username, DefaultRole)
		if err != nil {
			log.Error("failed to issue jwt", zap.Error(err))
			return nil, huma.Error500InternalServerError("internal server error")
		}

		resp := &tokenOutput{
			CacheControl: "no-store",
			Pragma:       "no-cache",
		}
		resp.Body.AccessToken = token
		resp.Body.TokenType = "Bearer"
		resp.Body.ExpiresIn = expiresIn
		return resp, nil
	})
}

// RegisterMeRoute mounts GET /api/v1/auth/me (BearerAuth) for any Verifier (Clerk or local JWT).
func RegisterMeRoute(api huma.API, verifier Verifier) {
	protectedGroup := RequireBearerAuth(api, verifier, "/api/v1/auth")
	huma.Register(protectedGroup, huma.Operation{
		OperationID: "auth-me",
		Method:      http.MethodGet,
		Path:        "/me",
		Summary:     "Get current authenticated principal",
		Description: "Returns the user_id and role decoded from the verified Bearer JWT.",
		Tags:        []string{"Auth"},
	}, func(ctx context.Context, _ *struct{}) (*meOutput, error) {
		principal, ok := PrincipalFromContext(ctx)
		if !ok {
			return nil, huma.Error401Unauthorized("missing authenticated principal")
		}
		return &meOutput{Body: principal}, nil
	})
}
