package auth

import (
	"context"
	"crypto/subtle"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/tinwritescode/C3/internal/config"
)

type tokenInput struct {
	Body struct {
		Username string `json:"username" minLength:"1" required:"true" example:"demo" doc:"Account username (dev default: demo)"`
		Password string `json:"password" minLength:"1" required:"true" example:"demo1234" doc:"Account password (dev default: demo1234)"`
	}
}

type tokenOutput struct {
	Body struct {
		AccessToken string `json:"access_token" doc:"Signed HS256 JWT bearer token"`
		TokenType   string `json:"token_type" example:"Bearer" doc:"HTTP Authorization scheme"`
		ExpiresIn   int64  `json:"expires_in" example:"3600" doc:"Token lifetime in seconds"`
	}
}

type meOutput struct {
	Body Principal
}

// RegisterRoutes mounts:
//   - POST /api/v1/auth/token (public): issues a JWT bearer token for testing in Scalar /docs.
//   - GET  /api/v1/auth/me    (BearerAuth): verifies the caller's token and returns their Principal.
func RegisterRoutes(api huma.API, tm *TokenManager, cfg config.Config) {
	publicGroup := huma.NewGroup(api, "/api/v1/auth")
	huma.Register(publicGroup, huma.Operation{
		OperationID: "issue-token",
		Method:      http.MethodPost,
		Path:        "/token",
		Summary:     "Issue JWT access token",
		Description: "Authenticates credentials and returns a Bearer JWT you can paste into Scalar's Auth panel to call protected endpoints.",
		Tags:        []string{"Auth"},
	}, func(_ context.Context, input *tokenInput) (*tokenOutput, error) {
		if cfg.AuthDemoUsername == "" || cfg.AuthDemoPassword == "" {
			return nil, huma.Error401Unauthorized("token issuance is disabled")
		}
		userMatch := subtle.ConstantTimeCompare([]byte(input.Body.Username), []byte(cfg.AuthDemoUsername)) == 1
		passMatch := subtle.ConstantTimeCompare([]byte(input.Body.Password), []byte(cfg.AuthDemoPassword)) == 1
		if !userMatch || !passMatch {
			return nil, huma.Error401Unauthorized("invalid username or password")
		}

		token, expiresIn, err := tm.Issue(input.Body.Username, "member")
		if err != nil {
			return nil, huma.Error500InternalServerError("failed to issue token")
		}

		resp := &tokenOutput{}
		resp.Body.AccessToken = token
		resp.Body.TokenType = "Bearer"
		resp.Body.ExpiresIn = expiresIn
		return resp, nil
	})

	protectedGroup := RequireBearerAuth(api, tm, "/api/v1/auth")
	huma.Register(protectedGroup, huma.Operation{
		OperationID: "auth-me",
		Method:      http.MethodGet,
		Path:        "/me",
		Summary:     "Get current authenticated principal",
		Description: "Returns the user_id and role decoded from the Bearer JWT.",
		Tags:        []string{"Auth"},
	}, func(ctx context.Context, _ *struct{}) (*meOutput, error) {
		principal, ok := PrincipalFromContext(ctx)
		if !ok {
			return nil, huma.Error401Unauthorized("missing authenticated principal")
		}
		return &meOutput{Body: principal}, nil
	})
}
