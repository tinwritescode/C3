package identity

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

// GoogleIssuerURL is Google's canonical OpenID Connect Core 1.0 discovery issuer.
const GoogleIssuerURL = "https://accounts.google.com"

// OIDCProvider abstracts OpenID Connect discovery, authorization URL generation
// (with PKCE S256 + nonce), token exchange, and ID Token cryptographic verification.
// Keeping this seam narrow lets Google, Auth0, Okta, Keycloak, and test fakes
// plug into identity.Service interchangeably.
type OIDCProvider interface {
	Info() ProviderInfo
	AuthCodeURL(state, nonce, codeVerifier string) string
	ExchangeAndVerify(ctx context.Context, code, codeVerifier, expectedNonce string) (OIDCClaims, error)
}

// OIDCProviderConfig configures a standards-compliant OIDC provider backed by
// github.com/coreos/go-oidc/v3 and golang.org/x/oauth2.
type OIDCProviderConfig struct {
	Name         string
	DisplayName  string
	IssuerURL    string
	ClientID     string
	ClientSecret string
	RedirectURL  string
	Scopes       []string
	HTTPClient   *http.Client // Optional custom client (useful for tests/timeouts)
}

// CoreOSOIDCProvider implements OIDCProvider using coreos/go-oidc/v3 (discovery,
// JWKS rotation, RS256/ES256 ID Token signature/aud/iss/exp verification) and
// golang.org/x/oauth2 (Authorization Code + RFC 7636 PKCE S256).
type CoreOSOIDCProvider struct {
	info       ProviderInfo
	oauth2Cfg  oauth2.Config
	verifier   *oidc.IDTokenVerifier
	httpClient *http.Client
}

// NewCoreOSOIDCProvider performs OIDC Discovery against cfg.IssuerURL
// (`/.well-known/openid-configuration`) and configures an ID Token verifier.
func NewCoreOSOIDCProvider(ctx context.Context, cfg OIDCProviderConfig) (*CoreOSOIDCProvider, error) {
	name := strings.ToLower(strings.TrimSpace(cfg.Name))
	if name == "" {
		return nil, errors.New("oidc provider name must not be empty")
	}
	if strings.TrimSpace(cfg.IssuerURL) == "" {
		return nil, fmt.Errorf("oidc provider %q: issuer URL must not be empty", name)
	}
	if strings.TrimSpace(cfg.ClientID) == "" || strings.TrimSpace(cfg.ClientSecret) == "" {
		return nil, fmt.Errorf("oidc provider %q: client ID and secret are required", name)
	}
	if strings.TrimSpace(cfg.RedirectURL) == "" {
		return nil, fmt.Errorf("oidc provider %q: redirect URL must not be empty", name)
	}

	if cfg.HTTPClient != nil {
		ctx = oidc.ClientContext(ctx, cfg.HTTPClient)
	}

	provider, err := oidc.NewProvider(ctx, cfg.IssuerURL)
	if err != nil {
		return nil, fmt.Errorf("oidc discovery for %q (%s): %w", name, cfg.IssuerURL, err)
	}

	scopes := cfg.Scopes
	if len(scopes) == 0 {
		scopes = []string{oidc.ScopeOpenID, "email", "profile"}
	}
	displayName := strings.TrimSpace(cfg.DisplayName)
	if displayName == "" {
		displayName = strings.ToUpper(name[:1]) + name[1:]
	}

	return &CoreOSOIDCProvider{
		info: ProviderInfo{
			Name:        name,
			DisplayName: displayName,
			Issuer:      cfg.IssuerURL,
		},
		oauth2Cfg: oauth2.Config{
			ClientID:     cfg.ClientID,
			ClientSecret: cfg.ClientSecret,
			RedirectURL:  cfg.RedirectURL,
			Endpoint:     provider.Endpoint(),
			Scopes:       scopes,
		},
		verifier:   provider.Verifier(&oidc.Config{ClientID: cfg.ClientID}),
		httpClient: cfg.HTTPClient,
	}, nil
}

// Info returns public metadata describing this OIDC provider.
func (p *CoreOSOIDCProvider) Info() ProviderInfo {
	return p.info
}

// AuthCodeURL builds the OAuth 2.1 / OIDC Core 1.0 authorization URL with
// CSRF state, replay-preventing nonce, and RFC 7636 PKCE S256 challenge.
func (p *CoreOSOIDCProvider) AuthCodeURL(state, nonce, codeVerifier string) string {
	return p.oauth2Cfg.AuthCodeURL(
		state,
		oauth2.S256ChallengeOption(codeVerifier),
		oidc.Nonce(nonce),
	)
}

// ExchangeAndVerify exchanges the authorization code using the PKCE verifier,
// validates the returned OIDC ID Token signature, issuer, audience, expiry, and
// constant-time nonce match, then extracts verified identity claims.
func (p *CoreOSOIDCProvider) ExchangeAndVerify(ctx context.Context, code, codeVerifier, expectedNonce string) (OIDCClaims, error) {
	if p.httpClient != nil {
		ctx = context.WithValue(ctx, oauth2.HTTPClient, p.httpClient)
	}

	token, err := p.oauth2Cfg.Exchange(ctx, code, oauth2.VerifierOption(codeVerifier))
	if err != nil {
		return OIDCClaims{}, fmt.Errorf("%w: exchange code: %w", ErrOIDCExchangeFailed, err)
	}

	rawIDToken, ok := token.Extra("id_token").(string)
	if !ok || rawIDToken == "" {
		return OIDCClaims{}, fmt.Errorf("%w: token response missing id_token", ErrOIDCExchangeFailed)
	}

	idToken, err := p.verifier.Verify(ctx, rawIDToken)
	if err != nil {
		return OIDCClaims{}, fmt.Errorf("%w: verify id_token: %w", ErrOIDCExchangeFailed, err)
	}

	if subtle.ConstantTimeCompare([]byte(idToken.Nonce), []byte(expectedNonce)) != 1 {
		return OIDCClaims{}, fmt.Errorf("%w: nonce mismatch", ErrOIDCExchangeFailed)
	}

	var parsed struct {
		Subject       string `json:"sub"`
		Email         string `json:"email"`
		EmailVerified bool   `json:"email_verified"`
		Name          string `json:"name"`
	}
	if err := idToken.Claims(&parsed); err != nil {
		return OIDCClaims{}, fmt.Errorf("%w: parse claims: %w", ErrOIDCExchangeFailed, err)
	}

	return OIDCClaims{
		Subject:       parsed.Subject,
		Email:         parsed.Email,
		EmailVerified: parsed.EmailVerified,
		DisplayName:   parsed.Name,
	}, nil
}
