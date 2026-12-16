package identity

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

// GoogleIssuerURL is Google's canonical OpenID Connect Core 1.0 discovery issuer.
const GoogleIssuerURL = "https://accounts.google.com"

var validProviderNameRegex = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

// OIDCProvider abstracts OpenID Connect discovery, authorization URL generation
// (with PKCE S256 + nonce), token exchange, ID Token cryptographic verification,
// and issuer-specific email auto-linking policy.
type OIDCProvider interface {
	Info() ProviderInfo
	AuthCodeURL(state, nonce, codeVerifier string) string
	ExchangeAndVerify(ctx context.Context, code, codeVerifier, expectedNonce string) (OIDCClaims, error)
	TrustsEmailForAutoLinking(claims OIDCClaims) bool
}

// OIDCProviderConfig configures a standards-compliant OIDC provider backed by
// github.com/coreos/go-oidc/v3 and golang.org/x/oauth2.
type OIDCProviderConfig struct {
	Name                 string
	DisplayName          string
	IssuerURL            string
	ClientID             string
	ClientSecret         string
	RedirectURL          string
	Scopes               []string
	TrustEmailForLinking bool         // Explicit opt-in for non-Google custom IdPs; Google uses Gmail/Workspace `hd` policy
	HTTPClient           *http.Client // Optional custom client (useful for tests/timeouts)
}

// CoreOSOIDCProvider implements OIDCProvider using coreos/go-oidc/v3 (discovery,
// JWKS rotation, RS256/ES256 ID Token signature/aud/iss/exp/azp verification) and
// golang.org/x/oauth2 (Authorization Code + RFC 7636 PKCE S256).
type CoreOSOIDCProvider struct {
	info                 ProviderInfo
	clientID             string
	trustEmailForLinking bool
	oauth2Cfg            oauth2.Config
	verifier             *oidc.IDTokenVerifier
	httpClient           *http.Client
}

// NewCoreOSOIDCProvider performs OIDC Discovery against cfg.IssuerURL
// (`/.well-known/openid-configuration`) and configures an ID Token verifier.
func NewCoreOSOIDCProvider(ctx context.Context, cfg OIDCProviderConfig) (*CoreOSOIDCProvider, error) {
	name := strings.ToLower(strings.TrimSpace(cfg.Name))
	if !validProviderNameRegex.MatchString(name) {
		return nil, fmt.Errorf("oidc provider name %q must match %s", name, validProviderNameRegex.String())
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
		// Safe ASCII capitalization because name is validated against validProviderNameRegex.
		displayName = strings.ToUpper(name[:1]) + name[1:]
	}

	return &CoreOSOIDCProvider{
		info: ProviderInfo{
			Name:        name,
			DisplayName: displayName,
			Issuer:      cfg.IssuerURL,
		},
		clientID:             cfg.ClientID,
		trustEmailForLinking: cfg.TrustEmailForLinking,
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
// validates the returned OIDC ID Token signature, issuer, audience, azp (OIDC Core §3.1.3.7),
// expiry, and constant-time nonce match, then extracts verified identity claims.
func (p *CoreOSOIDCProvider) ExchangeAndVerify(ctx context.Context, code, codeVerifier, expectedNonce string) (OIDCClaims, error) {
	if strings.TrimSpace(expectedNonce) == "" {
		return OIDCClaims{}, fmt.Errorf("%w: expected nonce must not be empty", ErrOIDCExchangeFailed)
	}
	if p.httpClient != nil {
		ctx = context.WithValue(ctx, oauth2.HTTPClient, p.httpClient)
	}

	token, err := p.oauth2Cfg.Exchange(ctx, code, oauth2.VerifierOption(codeVerifier))
	if err != nil {
		var retrieveErr *oauth2.RetrieveError
		if errors.As(err, &retrieveErr) && retrieveErr.Response != nil &&
			retrieveErr.Response.StatusCode >= http.StatusBadRequest &&
			retrieveErr.Response.StatusCode < http.StatusInternalServerError {
			return OIDCClaims{}, fmt.Errorf("%w: exchange code rejected: %w", ErrOIDCExchangeFailed, err)
		}
		return OIDCClaims{}, fmt.Errorf("%w: exchange code upstream error: %w", ErrOIDCProviderUnavailable, err)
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
		Subject       string   `json:"sub"`
		Email         string   `json:"email"`
		EmailVerified flexBool `json:"email_verified"`
		Name          string   `json:"name"`
		HostedDomain  string   `json:"hd"`
		AuthorizedPty string   `json:"azp"`
	}
	if err := idToken.Claims(&parsed); err != nil {
		return OIDCClaims{}, fmt.Errorf("%w: parse claims: %w", ErrOIDCExchangeFailed, err)
	}

	// OIDC Core §3.1.3.7: require aud to contain only our client_id (reject untrusted extra audiences)
	// and validate azp when present.
	if len(idToken.Audience) != 1 || idToken.Audience[0] != p.clientID {
		return OIDCClaims{}, fmt.Errorf("%w: id_token audience contains untrusted parties", ErrOIDCExchangeFailed)
	}
	if parsed.AuthorizedPty != "" && parsed.AuthorizedPty != p.clientID {
		return OIDCClaims{}, fmt.Errorf("%w: azp claim does not match client_id", ErrOIDCExchangeFailed)
	}

	return OIDCClaims{
		// Use canonical configured issuer (already verified by go-oidc) to prevent
		// Google's legacy "accounts.google.com" vs "https://accounts.google.com" split.
		Issuer:        p.info.Issuer,
		Subject:       parsed.Subject,
		Email:         parsed.Email,
		EmailVerified: bool(parsed.EmailVerified),
		DisplayName:   parsed.Name,
		HostedDomain:  strings.TrimSpace(parsed.HostedDomain),
	}, nil
}

// TrustsEmailForAutoLinking applies an issuer-specific trust policy for silently linking
// a newly seen (iss, sub) identity to an existing C3 account with the same email:
//   - Google: trusted ONLY for authoritative Google domains (@gmail.com, @googlemail.com)
//     or verified Google Workspace domains (`hd` claim present) — never arbitrary third-party
//     emails that Google previously verified.
//   - Other OIDC IdPs: trusted ONLY when explicitly opted-in via TrustEmailForLinking.
func (p *CoreOSOIDCProvider) TrustsEmailForAutoLinking(claims OIDCClaims) bool {
	if !claims.EmailVerified {
		return false
	}
	if strings.EqualFold(strings.TrimRight(p.info.Issuer, "/"), GoogleIssuerURL) {
		lowerEmail := strings.ToLower(strings.TrimSpace(claims.Email))
		return strings.HasSuffix(lowerEmail, "@gmail.com") ||
			strings.HasSuffix(lowerEmail, "@googlemail.com") ||
			claims.HostedDomain != ""
	}
	return p.trustEmailForLinking
}

// flexBool unmarshals both JSON booleans (`true`) and string booleans (`"true"`),
// handling IdPs that emit stringified `email_verified` claims while failing closed on any other value.
type flexBool bool

func (b *flexBool) UnmarshalJSON(data []byte) error {
	var rawBool bool
	if err := json.Unmarshal(data, &rawBool); err == nil {
		*b = flexBool(rawBool)
		return nil
	}
	var rawStr string
	if err := json.Unmarshal(data, &rawStr); err == nil {
		switch strings.ToLower(strings.TrimSpace(rawStr)) {
		case "true":
			*b = true
			return nil
		case "false", "":
			*b = false
			return nil
		}
	}
	return errors.New("invalid boolean value")
}
