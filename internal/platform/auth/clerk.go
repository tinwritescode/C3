package auth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/clerk/clerk-sdk-go/v2"
	clerkhttp "github.com/clerk/clerk-sdk-go/v2/http"
	"github.com/clerk/clerk-sdk-go/v2/jwks"
)

// ClerkConfig configures Clerk session JWT verification via github.com/clerk/clerk-sdk-go/v2.
// Provide SecretKey (JWKS fetched & cached by Clerk SDK) and/or JWTKey (static PEM key for
// zero-network verification).
type ClerkConfig struct {
	SecretKey         string
	JWTKey            string
	AuthorizedParties []string
	ProxyURL          string
	Leeway            time.Duration

	// Optional overrides for tests or custom Clerk Backend API endpoints.
	BackendURL string
	HTTPClient *http.Client
	Clock      clerk.Clock
}

// ClerkVerifier validates Clerk session JWTs using Clerk's official Go SDK v2
// (including its built-in 1-hour JWKS cache, key rotation refresh, issuer checks,
// and optional authorized-party validation).
type ClerkVerifier struct {
	mw func(http.Handler) http.Handler
}

// NewClerkVerifier constructs a validated ClerkVerifier.
func NewClerkVerifier(cfg ClerkConfig) (*ClerkVerifier, error) {
	secretKey := strings.TrimSpace(cfg.SecretKey)
	jwtKey := strings.TrimSpace(cfg.JWTKey)
	if secretKey == "" && jwtKey == "" {
		return nil, errors.New("clerk auth requires CLERK_SECRET_KEY or CLERK_JWT_KEY")
	}

	var opts []clerkhttp.AuthorizationOption

	if jwtKey != "" {
		// Validate the static PEM key immediately at startup instead of failing on first request.
		jwkOpt := clerkhttp.JSONWebKey(jwtKey)
		if err := jwkOpt(&clerkhttp.AuthorizationParams{}); err != nil {
			return nil, fmt.Errorf("invalid CLERK_JWT_KEY: %w", err)
		}
		opts = append(opts, jwkOpt)
	} else {
		backendCfg := &clerk.BackendConfig{
			Key: clerk.String(secretKey),
		}
		if u := strings.TrimSpace(cfg.BackendURL); u != "" {
			backendCfg.URL = clerk.String(u)
		}
		if cfg.HTTPClient != nil {
			backendCfg.HTTPClient = cfg.HTTPClient
		} else {
			backendCfg.HTTPClient = &http.Client{Timeout: 10 * time.Second}
		}
		jwksClient := jwks.NewClient(&clerk.ClientConfig{BackendConfig: *backendCfg})
		opts = append(opts, clerkhttp.JWKSClient(jwksClient))
	}

	if len(cfg.AuthorizedParties) > 0 {
		allowed := make(map[string]struct{}, len(cfg.AuthorizedParties))
		for _, raw := range cfg.AuthorizedParties {
			if p := strings.TrimSpace(raw); p != "" {
				allowed[p] = struct{}{}
			}
		}
		if len(allowed) > 0 {
			opts = append(opts, clerkhttp.AuthorizedParty(func(azp string) bool {
				_, ok := allowed[azp]
				return ok
			}))
		}
	}

	if proxyURL := strings.TrimSpace(cfg.ProxyURL); proxyURL != "" {
		opts = append(opts, clerkhttp.ProxyURL(proxyURL))
	}
	if cfg.Leeway > 0 {
		opts = append(opts, clerkhttp.Leeway(cfg.Leeway))
	}
	if cfg.Clock != nil {
		opts = append(opts, clerkhttp.Clock(cfg.Clock))
	}

	return &ClerkVerifier{
		mw: clerkhttp.WithHeaderAuthorization(opts...),
	}, nil
}

// Verify implements Verifier by validating a Clerk Bearer JWT and mapping the verified
// Clerk SessionClaims to C3's transport-agnostic Principal.
func (v *ClerkVerifier) Verify(ctx context.Context, rawToken string) (Principal, error) {
	if strings.TrimSpace(rawToken) == "" {
		return Principal{}, errors.New("empty bearer token")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "/", nil)
	if err != nil {
		return Principal{}, fmt.Errorf("create verification request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+rawToken)

	var (
		claims *clerk.SessionClaims
		ok     bool
	)
	v.mw(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		claims, ok = clerk.SessionClaimsFromContext(r.Context())
	})).ServeHTTP(&discardResponseWriter{header: make(http.Header)}, req)

	if !ok || claims == nil || claims.Subject == "" {
		return Principal{}, errors.New("invalid clerk bearer token")
	}

	role := claims.ActiveOrganizationRole
	if role == "" {
		role = "member"
	}

	return Principal{
		UserID: claims.Subject,
		Role:   role,
	}, nil
}

type discardResponseWriter struct {
	header http.Header
}

func (w *discardResponseWriter) Header() http.Header         { return w.header }
func (w *discardResponseWriter) Write(p []byte) (int, error) { return len(p), nil }
func (w *discardResponseWriter) WriteHeader(int)             {}
