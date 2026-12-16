package auth

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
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
	maxJWKSResponseBytes       = 1 << 20 // 1 MiB safety cap for JWKS JSON payload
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

// buildRateLimitedJWKSClient clones or creates an HTTP client whose transport coalesces
// concurrent JWKS refreshes (preventing thundering-herd 401s on cold start / hourly expiry)
// while rate-limiting distinct refresh cycles (preventing unauthenticated random-"kid" sprays
// from exhausting Clerk's Backend API quota).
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
	timeout := cloned.Timeout
	if timeout <= 0 {
		timeout = defaultJWKSHTTPTimeout
	}
	cloned.Transport = &jwksRoundTripper{
		base:    baseTransport,
		timeout: timeout,
		limiter: rate.NewLimiter(rate.Every(defaultJWKSRefreshInterval), defaultJWKSRefreshBurst),
	}
	return &cloned
}

type jwksFetchCall struct {
	done       chan struct{}
	status     string
	statusCode int
	proto      string
	protoMajor int
	protoMinor int
	header     http.Header
	body       []byte
	err        error
}

type jwksRoundTripper struct {
	base    http.RoundTripper
	timeout time.Duration
	limiter *rate.Limiter

	mu       sync.Mutex
	inFlight *jwksFetchCall
}

func (rt *jwksRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	rt.mu.Lock()
	call := rt.inFlight
	if call == nil {
		if !rt.limiter.Allow() {
			rt.mu.Unlock()
			return nil, errors.New("jwks refresh rate limit exceeded")
		}
		call = &jwksFetchCall{done: make(chan struct{})}
		rt.inFlight = call
		rt.mu.Unlock()

		// Decouple the shared upstream fetch from any single caller's cancellation so
		// concurrent waiters still receive the JWKS response if the first caller disconnects.
		fetchReq := req.Clone(context.WithoutCancel(req.Context()))
		go rt.executeFetch(fetchReq, call)
	} else {
		rt.mu.Unlock()
	}

	select {
	case <-call.done:
		if call.err != nil {
			return nil, call.err
		}
		return &http.Response{
			Status:        call.status,
			StatusCode:    call.statusCode,
			Proto:         call.proto,
			ProtoMajor:    call.protoMajor,
			ProtoMinor:    call.protoMinor,
			Header:        call.header.Clone(),
			Body:          io.NopCloser(bytes.NewReader(call.body)),
			ContentLength: int64(len(call.body)),
			Request:       req,
		}, nil
	case <-req.Context().Done():
		return nil, req.Context().Err()
	}
}

func (rt *jwksRoundTripper) executeFetch(req *http.Request, call *jwksFetchCall) {
	defer func() {
		rt.mu.Lock()
		if rt.inFlight == call {
			rt.inFlight = nil
		}
		close(call.done)
		rt.mu.Unlock()
	}()

	ctx, cancel := context.WithTimeout(req.Context(), rt.timeout)
	defer cancel()

	resp, err := rt.base.RoundTrip(req.WithContext(ctx))
	if err != nil {
		call.err = err
		return
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxJWKSResponseBytes+1))
	if err != nil {
		call.err = err
		return
	}
	if len(body) > maxJWKSResponseBytes {
		call.err = errors.New("jwks response exceeds maximum size")
		return
	}

	call.status = resp.Status
	call.statusCode = resp.StatusCode
	call.proto = resp.Proto
	call.protoMajor = resp.ProtoMajor
	call.protoMinor = resp.ProtoMinor
	call.header = resp.Header.Clone()
	call.body = body
}

type discardResponseWriter struct {
	header http.Header
}

func (w *discardResponseWriter) Header() http.Header         { return w.header }
func (w *discardResponseWriter) Write(p []byte) (int, error) { return len(p), nil }
func (w *discardResponseWriter) WriteHeader(int)             {}
