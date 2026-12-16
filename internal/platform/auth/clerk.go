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
	"golang.org/x/time/rate"
)

const (
	defaultJWKSHTTPTimeout     = 10 * time.Second
	defaultJWKSRefreshInterval = 10 * time.Second
	defaultJWKSRefreshBurst    = 2
)

// ClerkConfig configures Clerk session JWT verification via github.com/clerk/clerk-sdk-go/v2.
// Provide SecretKey (JWKS fetched & cached by Clerk SDK) and/or JWTKey (static PEM key for
// zero-network verification).
type ClerkConfig struct {
	SecretKey         string
	JWTKey            string
	AuthorizedParties []string
	ProxyURL          string

	// Optional overrides for tests or custom Clerk Backend API endpoints.
	BackendURL string
	HTTPClient *http.Client
}

// ClerkVerifier validates Clerk session JWTs using Clerk's official Go SDK v2
// (including its built-in 1-hour JWKS cache, key rotation refresh, issuer checks,
// session-scope enforcement, and optional authorized-party validation).
type ClerkVerifier struct {
	mw func(http.Handler) http.Handler
}

// NewClerkVerifier constructs a validated ClerkVerifier.
func NewClerkVerifier(cfg ClerkConfig) (*ClerkVerifier, error) {
	secretKey := strings.TrimSpace(cfg.SecretKey)
	jwtKey := strings.TrimSpace(strings.ReplaceAll(cfg.JWTKey, `\n`, "\n"))
	if secretKey == "" && jwtKey == "" {
		return nil, errors.New("clerk auth requires CLERK_SECRET_KEY or CLERK_JWT_KEY")
	}

	var opts []clerkhttp.AuthorizationOption

	if jwtKey != "" {
		// Parse and validate the static PEM key once at startup so requests reuse the parsed JWK
		// with zero per-request ASN.1 / PEM parsing overhead.
		parsed := &clerkhttp.AuthorizationParams{}
		if err := clerkhttp.JSONWebKey(jwtKey)(parsed); err != nil {
			return nil, fmt.Errorf("invalid CLERK_JWT_KEY: %w", err)
		}
		if parsed.JWK == nil {
			return nil, errors.New("invalid CLERK_JWT_KEY: empty key")
		}
		staticJWK := parsed.JWK
		opts = append(opts, func(params *clerkhttp.AuthorizationParams) error {
			params.JWK = staticJWK
			return nil
		})
	} else {
		httpClient := buildRateLimitedJWKSClient(cfg.HTTPClient)
		backendCfg := &clerk.BackendConfig{
			Key:        clerk.String(secretKey),
			HTTPClient: httpClient,
		}
		if u := strings.TrimSpace(cfg.BackendURL); u != "" {
			backendCfg.URL = clerk.String(u)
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
		if len(allowed) == 0 {
			return nil, errors.New("CLERK_AUTHORIZED_PARTIES must contain at least one non-empty origin when set")
		}
		opts = append(opts, clerkhttp.AuthorizedParty(func(azp string) bool {
			_, ok := allowed[azp]
			return ok
		}))
	}

	if proxyURL := strings.TrimSpace(cfg.ProxyURL); proxyURL != "" {
		opts = append(opts, clerkhttp.ProxyURL(proxyURL))
	}

	return &ClerkVerifier{
		mw: clerkhttp.WithHeaderAuthorization(opts...),
	}, nil
}

// Verify implements Verifier by validating a Clerk session Bearer JWT and mapping the verified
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

	// Require a real, expiring Clerk session token (sid + exp + sub) so custom non-session
	// JWT templates signed by the same key cannot be replayed against C3 endpoints.
	if !ok || claims == nil || claims.Subject == "" || claims.SessionID == "" || claims.Expiry == nil {
		return Principal{}, errors.New("invalid clerk bearer token")
	}

	role := claims.ActiveOrganizationRole
	if role == "" {
		role = DefaultRole
	}

	return Principal{
		UserID: claims.Subject,
		Role:   role,
	}, nil
}

// buildRateLimitedJWKSClient clones or creates an HTTP client whose transport rate-limits
// outbound JWKS refreshes. This prevents unauthenticated requests with random unknown "kid"
// headers from hammering Clerk's Backend API quota while still allowing normal key rotation.
func buildRateLimitedJWKSClient(base *http.Client) *http.Client {
	var cloned http.Client
	if base != nil {
		cloned = *base
	} else {
		cloned.Timeout = defaultJWKSHTTPTimeout
	}
	baseTransport := cloned.Transport
	if baseTransport == nil {
		baseTransport = http.DefaultTransport
	}
	cloned.Transport = &rateLimitedRoundTripper{
		base:    baseTransport,
		limiter: rate.NewLimiter(rate.Every(defaultJWKSRefreshInterval), defaultJWKSRefreshBurst),
	}
	return &cloned
}

type rateLimitedRoundTripper struct {
	base    http.RoundTripper
	limiter *rate.Limiter
}

func (rt *rateLimitedRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if !rt.limiter.Allow() {
		return nil, errors.New("jwks refresh rate limit exceeded")
	}
	return rt.base.RoundTrip(req)
}

type discardResponseWriter struct {
	header http.Header
}

func (w *discardResponseWriter) Header() http.Header         { return w.header }
func (w *discardResponseWriter) Write(p []byte) (int, error) { return len(p), nil }
func (w *discardResponseWriter) WriteHeader(int)             {}
