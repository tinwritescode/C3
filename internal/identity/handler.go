package identity

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	"go.uber.org/zap"

	"github.com/tinwritescode/C3/internal/platform/auth"
	"github.com/tinwritescode/C3/internal/platform/httpserver"
)

const oidcBindingCookieName = "c3_oidc_bind"

// Handler is the thin Huma v2 transport adapter for Passwordless, OIDC, and
// Refresh Token rotation endpoints.
type Handler struct {
	service       *Service
	secureCookies bool
	log           *zap.Logger
}

// NewHandler wires the HTTP transport adapter to identity.Service.
// Set secureCookies=true when serving over HTTPS (e.g. production).
func NewHandler(service *Service, secureCookies bool, log *zap.Logger) *Handler {
	if log == nil {
		log = zap.NewNop()
	}
	return &Handler{
		service:       service,
		secureCookies: secureCookies,
		log:           log,
	}
}

// RegisterPublicRoutes mounts unauthenticated Passwordless, OIDC, Exchange, Refresh, and Logout endpoints.
func (h *Handler) RegisterPublicRoutes(api huma.API) {
	group := huma.NewGroup(api, "/api/v1/auth")

	huma.Register(group, huma.Operation{
		OperationID:   "passwordless-start",
		Method:        http.MethodPost,
		Path:          "/passwordless/start",
		Summary:       "Start Passwordless sign-in (Email OTP + Magic Link)",
		Description:   "Generates a single-use 6-digit OTP and Magic Link token, stores only keyed HMAC/SHA-256 hashes, enforces a per-email resend cooldown, and dispatches them via the configured Mailer seam. Returns 202 Accepted for valid email syntax (anti-enumeration; returns 500 if the mail provider itself fails).",
		Tags:          []string{"Auth"},
		DefaultStatus: http.StatusAccepted,
	}, h.startPasswordless)

	huma.Register(group, huma.Operation{
		OperationID: "passwordless-verify",
		Method:      http.MethodPost,
		Path:        "/passwordless/verify",
		Summary:     "Verify Passwordless Email OTP or Magic Link token",
		Description: "Provide either `{email, code}` (6-digit OTP) or `{token}` (Magic Link token via POST so email security scanners cannot prefetch-consume the link). Returns a short-lived JWT and rotating refresh token with `Cache-Control: no-store`.",
		Tags:        []string{"Auth"},
	}, h.verifyPasswordless)

	huma.Register(group, huma.Operation{
		OperationID: "oidc-list-providers",
		Method:      http.MethodGet,
		Path:        "/oidc/providers",
		Summary:     "List configured OIDC providers",
		Description: "Returns public metadata for every enabled OIDC identity provider (e.g., Google, Auth0, Okta, Keycloak) so clients know which sign-in buttons to display.",
		Tags:        []string{"Auth"},
	}, h.listProviders)

	huma.Register(group, huma.Operation{
		OperationID:   "oidc-start",
		Method:        http.MethodGet,
		Path:          "/oidc/{provider}/start",
		Summary:       "Start OIDC Authorization Code + PKCE (S256) flow",
		Description:   "Creates a single-use server-side state, browser-binding HttpOnly cookie (RFC 9700 Login CSRF defense), nonce, and PKCE S256 verifier, then redirects (302 Found) to the OIDC provider's authorization endpoint. Pass `?redirect=false` to inspect the authorization URL as JSON.",
		Tags:          []string{"Auth"},
		DefaultStatus: http.StatusFound,
	}, h.startOIDC)

	huma.Register(group, huma.Operation{
		OperationID: "oidc-callback",
		Method:      http.MethodGet,
		Path:        "/oidc/{provider}/callback",
		Summary:     "Complete OIDC callback and return tokens or redirect with a 60s single-use exchange code",
		Description: "Verifies the browser-binding cookie, consumes the single-use state, exchanges the authorization code with the PKCE verifier, verifies the signed OIDC ID Token and nonce, and either redirects (302 Found) to `redirect_to?code=<exchange_code>` for SPAs or returns a JSON TokenPair directly when `redirect_to` was omitted.",
		Tags:        []string{"Auth"},
	}, h.oidcCallback)

	huma.Register(group, huma.Operation{
		OperationID: "oidc-exchange",
		Method:      http.MethodPost,
		Path:        "/oidc/exchange",
		Summary:     "Exchange a 60s single-use OIDC handoff code for C3 tokens",
		Description: "SPAs redirected from `/api/v1/auth/oidc/{provider}/callback?code=...` submit the single-use exchange code here over POST so access and refresh tokens never appear in browser URLs or history.",
		Tags:        []string{"Auth"},
	}, h.exchangeOIDCCode)

	huma.Register(group, huma.Operation{
		OperationID: "auth-refresh",
		Method:      http.MethodPost,
		Path:        "/refresh",
		Summary:     "Rotate refresh token (RFC 9700 reuse detection)",
		Description: "Atomically exchanges a single-use refresh token for a new access JWT and rotated refresh token. Presenting an already-rotated token immediately revokes the entire session family and returns 401.",
		Tags:        []string{"Auth"},
	}, h.refresh)

	huma.Register(group, huma.Operation{
		OperationID:   "auth-logout",
		Method:        http.MethodPost,
		Path:          "/logout",
		Summary:       "Revoke refresh token session family",
		Description:   "Revokes the refresh token family associated with the submitted refresh token so no further tokens can be minted for that session.",
		Tags:          []string{"Auth"},
		DefaultStatus: http.StatusNoContent,
	}, h.logout)
}

// RegisterProtectedRoutes mounts JWT-authenticated user profile endpoints.
func (h *Handler) RegisterProtectedRoutes(protectedAPI huma.API) {
	huma.Register(protectedAPI, huma.Operation{
		OperationID: "auth-profile",
		Method:      http.MethodGet,
		Path:        "/api/v1/auth/profile",
		Summary:     "Get authenticated user profile and linked OIDC identities",
		Description: "Returns the persisted user record and all linked external OIDC identities (e.g., Google) for the verified JWT subject.",
		Tags:        []string{"Auth"},
	}, h.profile)
}

type startPasswordlessInput struct {
	Body struct {
		Email string `json:"email" format:"email" maxLength:"254" required:"true" example:"alice@example.com" doc:"User email address to receive the 6-digit OTP and Magic Link"`
	}
}

type startPasswordlessOutput struct {
	Body struct {
		Message string `json:"message" example:"If the email is valid, a sign-in code and magic link have been sent." doc:"Anti-enumeration acknowledgement"`
	}
}

type verifyPasswordlessInput struct {
	Body struct {
		Email string `json:"email,omitempty" format:"email" maxLength:"254" example:"alice@example.com" doc:"Email address (required when verifying a 6-digit OTP code)"`
		Code  string `json:"code,omitempty" minLength:"6" maxLength:"6" example:"482910" doc:"6-digit one-time verification code"`
		Token string `json:"token,omitempty" minLength:"16" maxLength:"256" doc:"One-time magic link token (alternative to email + code)"`
	}
}

type tokenPairOutput struct {
	CacheControl string `header:"Cache-Control" example:"no-store" doc:"RFC 6749 §5.1 cache protection"`
	Pragma       string `header:"Pragma" example:"no-cache" doc:"RFC 6749 §5.1 legacy proxy cache protection"`
	Body         TokenPair
}

type listProvidersOutput struct {
	Body struct {
		Providers []ProviderInfo `json:"providers" doc:"Enabled OIDC providers ready for /api/v1/auth/oidc/{provider}/start"`
	}
}

type startOIDCInput struct {
	Provider   string `path:"provider" example:"google" doc:"OIDC provider name (e.g. google)"`
	Redirect   bool   `query:"redirect" default:"true" doc:"When true (default), responds with 302 Found Location redirect; when false, returns JSON with authorization_url"`
	RedirectTo string `query:"redirect_to" maxLength:"512" doc:"Optional post-login SPA redirect URL (must match OIDC_ALLOWED_REDIRECT_ORIGINS); callback appends a 60s single-use ?code=..."`
}

type startOIDCOutput struct {
	Status       int
	Location     string `header:"Location" doc:"OIDC authorization endpoint URL (populated when redirect=true)"`
	CacheControl string `header:"Cache-Control" example:"no-store"`
	Pragma       string `header:"Pragma" example:"no-cache"`
	SetCookie    string `header:"Set-Cookie" doc:"Short-lived HttpOnly browser-binding cookie (RFC 9700 Login CSRF protection)"`
	Body         struct {
		Provider         string `json:"provider" example:"google" doc:"Selected OIDC provider name"`
		AuthorizationURL string `json:"authorization_url" doc:"OIDC Core 1.0 + PKCE S256 authorization URL"`
	}
}

type oidcCallbackInput struct {
	Provider      string `path:"provider" example:"google" doc:"OIDC provider name"`
	State         string `query:"state" required:"true" doc:"Single-use CSRF state returned by the OIDC provider"`
	Code          string `query:"code" doc:"Authorization code returned by the OIDC provider"`
	Error         string `query:"error" doc:"Optional OAuth 2.0 error code returned when the user denies consent"`
	BindingCookie string `cookie:"c3_oidc_bind" doc:"HttpOnly browser-binding cookie set by /oidc/{provider}/start"`
}

type oidcCallbackOutput struct {
	Status       int
	Location     string `header:"Location" doc:"SPA redirect URL carrying a 60s single-use ?code=... (when redirect_to was requested)"`
	CacheControl string `header:"Cache-Control" example:"no-store"`
	Pragma       string `header:"Pragma" example:"no-cache"`
	SetCookie    string `header:"Set-Cookie" doc:"Clears the single-use browser-binding cookie"`
	Body         *TokenPair
}

type exchangeOIDCInput struct {
	BindingCookie string `cookie:"c3_oidc_bind" doc:"HttpOnly browser-binding cookie carried from /oidc/{provider}/start"`
	Body          struct {
		Code string `json:"code" minLength:"16" maxLength:"256" required:"true" doc:"60-second single-use exchange code received on SPA redirect"`
	}
}

type exchangeOIDCOutput struct {
	CacheControl string `header:"Cache-Control" example:"no-store"`
	Pragma       string `header:"Pragma" example:"no-cache"`
	SetCookie    string `header:"Set-Cookie" doc:"Clears the single-use browser-binding cookie after exchange"`
	Body         TokenPair
}

type refreshInput struct {
	Body struct {
		RefreshToken string `json:"refresh_token" minLength:"16" maxLength:"256" required:"true" doc:"Current single-use opaque refresh token"`
	}
}

type logoutInput struct {
	Body struct {
		RefreshToken string `json:"refresh_token" maxLength:"256" required:"true" doc:"Refresh token whose session family should be revoked"`
	}
}

type profileOutput struct {
	Body UserProfile
}

func (h *Handler) startPasswordless(ctx context.Context, input *startPasswordlessInput) (*startPasswordlessOutput, error) {
	if err := h.service.StartPasswordless(ctx, input.Body.Email); err != nil {
		return nil, h.mapDomainError(err)
	}
	resp := &startPasswordlessOutput{}
	resp.Body.Message = "If the email is valid, a sign-in code and magic link have been sent."
	return resp, nil
}

func (h *Handler) verifyPasswordless(ctx context.Context, input *verifyPasswordlessInput) (*tokenPairOutput, error) {
	hasToken := strings.TrimSpace(input.Body.Token) != ""
	hasOTP := strings.TrimSpace(input.Body.Email) != "" || strings.TrimSpace(input.Body.Code) != ""

	if hasToken && hasOTP {
		return nil, huma.Error422UnprocessableEntity("provide either token or email + code, not both")
	}
	if !hasToken && !hasOTP {
		return nil, huma.Error422UnprocessableEntity("provide either email + 6-digit code or magic token")
	}

	var (
		pair TokenPair
		err  error
	)
	if hasToken {
		pair, err = h.service.VerifyMagicLink(ctx, input.Body.Token)
	} else {
		pair, err = h.service.VerifyPasswordlessOTP(ctx, input.Body.Email, input.Body.Code)
	}
	if err != nil {
		return nil, h.mapDomainError(err)
	}
	return newTokenPairOutput(pair), nil
}

func (h *Handler) listProviders(_ context.Context, _ *struct{}) (*listProvidersOutput, error) {
	resp := &listProvidersOutput{}
	resp.Body.Providers = h.service.ListProviders()
	return resp, nil
}

func (h *Handler) startOIDC(ctx context.Context, input *startOIDCInput) (*startOIDCOutput, error) {
	res, err := h.service.StartOIDC(ctx, input.Provider, input.RedirectTo)
	if err != nil {
		return nil, h.mapDomainError(err)
	}

	cookie := &http.Cookie{
		Name:     oidcBindingCookieName,
		Value:    res.BrowserBindingCookie,
		Path:     "/api/v1/auth/oidc",
		MaxAge:   int(h.service.cfg.OIDCStateTTL.Seconds()),
		HttpOnly: true,
		Secure:   h.secureCookies,
		SameSite: http.SameSiteLaxMode,
	}

	resp := &startOIDCOutput{
		Status:       http.StatusOK,
		CacheControl: "no-store",
		Pragma:       "no-cache",
		SetCookie:    cookie.String(),
	}
	resp.Body.Provider = strings.ToLower(strings.TrimSpace(input.Provider))
	resp.Body.AuthorizationURL = res.AuthorizationURL
	if input.Redirect {
		resp.Status = http.StatusFound
		resp.Location = res.AuthorizationURL
	}
	return resp, nil
}

func (h *Handler) oidcCallback(ctx context.Context, input *oidcCallbackInput) (*oidcCallbackOutput, error) {
	res, err := h.service.CompleteOIDC(ctx, input.Provider, input.State, input.Code, input.Error, input.BindingCookie)
	if err != nil {
		return nil, h.mapDomainError(err)
	}

	out := &oidcCallbackOutput{
		Status:       http.StatusOK,
		CacheControl: "no-store",
		Pragma:       "no-cache",
		Body:         res.TokenPair,
	}
	if res.RedirectURL != "" {
		// Keep c3_oidc_bind alive until the SPA completes POST /api/v1/auth/oidc/exchange.
		out.Status = http.StatusFound
		out.Location = res.RedirectURL
		out.Body = nil
	} else {
		out.SetCookie = h.clearBindingCookie()
	}
	return out, nil
}

func (h *Handler) exchangeOIDCCode(ctx context.Context, input *exchangeOIDCInput) (*exchangeOIDCOutput, error) {
	pair, err := h.service.ExchangeOIDCCode(ctx, input.Body.Code, input.BindingCookie)
	if err != nil {
		return nil, h.mapDomainError(err)
	}
	return &exchangeOIDCOutput{
		CacheControl: "no-store",
		Pragma:       "no-cache",
		SetCookie:    h.clearBindingCookie(),
		Body:         pair,
	}, nil
}

func (h *Handler) clearBindingCookie() string {
	return (&http.Cookie{
		Name:     oidcBindingCookieName,
		Value:    "",
		Path:     "/api/v1/auth/oidc",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   h.secureCookies,
		SameSite: http.SameSiteLaxMode,
	}).String()
}

func (h *Handler) refresh(ctx context.Context, input *refreshInput) (*tokenPairOutput, error) {
	pair, err := h.service.Refresh(ctx, input.Body.RefreshToken)
	if err != nil {
		return nil, h.mapDomainError(err)
	}
	return newTokenPairOutput(pair), nil
}

func (h *Handler) logout(ctx context.Context, input *logoutInput) (*struct{}, error) {
	if err := h.service.Logout(ctx, input.Body.RefreshToken); err != nil {
		return nil, h.mapDomainError(err)
	}
	return nil, nil
}

func (h *Handler) profile(ctx context.Context, _ *struct{}) (*profileOutput, error) {
	principal, ok := auth.PrincipalFromContext(ctx)
	if !ok || strings.TrimSpace(principal.UserID) == "" {
		return nil, huma.Error401Unauthorized("missing authenticated principal")
	}
	userID, err := uuid.Parse(principal.UserID)
	if err != nil {
		return nil, huma.Error404NotFound("no persisted user profile for non-UUID demo subject")
	}
	prof, err := h.service.GetProfile(ctx, userID)
	if err != nil {
		return nil, h.mapDomainError(err)
	}
	return &profileOutput{Body: prof}, nil
}

func newTokenPairOutput(pair TokenPair) *tokenPairOutput {
	return &tokenPairOutput{
		CacheControl: "no-store",
		Pragma:       "no-cache",
		Body:         pair,
	}
}

func (h *Handler) mapDomainError(err error) error {
	switch {
	case errors.Is(err, ErrUserNotFound), errors.Is(err, ErrProviderNotConfigured):
		return huma.Error404NotFound(err.Error())
	case errors.Is(err, ErrEmailLinkRequiresVerification):
		return huma.Error409Conflict(err.Error())
	case errors.Is(err, ErrInvalidEmail), errors.Is(err, ErrInvalidRedirectTarget):
		return huma.Error422UnprocessableEntity(err.Error())
	case errors.Is(err, ErrTooManyAttempts):
		return huma.Error429TooManyRequests(err.Error())
	case errors.Is(err, ErrInvalidOTPCode),
		errors.Is(err, ErrInvalidMagicToken),
		errors.Is(err, ErrInvalidOIDCState),
		errors.Is(err, ErrUnverifiedOIDCEmail),
		errors.Is(err, ErrOIDCExchangeFailed),
		errors.Is(err, ErrOIDCAccessDenied),
		errors.Is(err, ErrInvalidExchangeCode),
		errors.Is(err, ErrInvalidRefreshToken),
		errors.Is(err, ErrRefreshTokenReused):
		return huma.Error401Unauthorized(err.Error())
	case errors.Is(err, ErrOIDCProviderUnavailable):
		return huma.Error502BadGateway(err.Error())
	default:
		return httpserver.InternalError(h.log, err)
	}
}
