package idempotency

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humaecho"
	"github.com/labstack/echo/v4"
	"go.uber.org/zap"

	"github.com/tinwritescode/C3/internal/platform/auth"
)

// replayableHeaders lists response headers captured and replayed alongside the body
// so replayed responses preserve RFC 9110 ETag / Location / Link semantics.
var replayableHeaders = []string{"ETag", "Location", "Link"}

// Middleware enforces Idempotency-Key deduplication for POST endpoints on a Huma group:
//   - Same key + same payload while in-flight -> 409 Conflict
//   - Same key + different payload            -> 422 Unprocessable Entity
//   - Same key + same payload after success   -> exact cached status, headers (incl. ETag),
//     & body + Idempotency-Replayed: true
//   - Transient 5xx failure                   -> releases key so client can safely retry
func Middleware(api huma.API, store Store, ttl time.Duration, log *zap.Logger) func(ctx huma.Context, next func(huma.Context)) {
	if ttl <= 0 {
		ttl = DefaultTTL
	}
	if log == nil {
		log = zap.NewNop()
	}

	return func(ctx huma.Context, next func(huma.Context)) {
		if store == nil || ctx.Method() != http.MethodPost {
			next(ctx)
			return
		}

		key := normalizeIdempotencyKey(ctx.Header(HeaderName))
		if key == "" {
			next(ctx)
			return
		}
		if len(key) > MaxKeyLength {
			_ = huma.WriteErr(api, ctx, http.StatusBadRequest, "Idempotency-Key must be at most 128 characters")
			return
		}

		ec := humaecho.UnwrapV4(ctx)
		req := ec.Request()
		bodyBytes, err := io.ReadAll(req.Body)
		if err != nil {
			if errors.Is(err, echo.ErrStatusRequestEntityTooLarge) {
				_ = huma.WriteErr(api, ctx, http.StatusRequestEntityTooLarge, "request body exceeds maximum allowed size")
				return
			}
			_ = huma.WriteErr(api, ctx, http.StatusBadRequest, "failed to read request body")
			return
		}
		req.Body = io.NopCloser(bytes.NewReader(bodyBytes))

		principalID := "anonymous"
		if p, ok := auth.PrincipalFromContext(ctx.Context()); ok && p.UserID != "" {
			principalID = p.UserID
		}

		reqHash := hashRequest(ctx.Method(), req.URL.Path, bodyBytes)
		claim, err := store.Claim(ctx.Context(), Record{
			PrincipalID: principalID,
			Key:         key,
			Method:      ctx.Method(),
			Path:        req.URL.Path,
			RequestHash: reqHash,
			ExpiresAt:   time.Now().UTC().Add(ttl),
		})
		if err != nil {
			log.Error("idempotency claim failed", zap.Error(err))
			_ = huma.WriteErr(api, ctx, http.StatusInternalServerError, "internal server error")
			return
		}

		if !claim.Acquired && claim.Existing != nil {
			existing := claim.Existing
			if existing.RequestHash != reqHash {
				_ = huma.WriteErr(api, ctx, http.StatusUnprocessableEntity,
					"Idempotency-Key was already used with a different request payload")
				return
			}
			if existing.Status == StatusInProgress {
				_ = huma.WriteErr(api, ctx, http.StatusConflict,
					"a request with this Idempotency-Key is currently in progress")
				return
			}

			ct := existing.ContentType
			if ct == "" {
				ct = "application/json"
			}
			ctx.SetHeader("Content-Type", ct)
			for name, val := range existing.ResponseHeaders {
				if val != "" {
					ctx.SetHeader(name, val)
				}
			}
			ctx.SetHeader(ReplayedHeader, "true")
			ctx.SetStatus(existing.ResponseCode)
			_, _ = ctx.BodyWriter().Write(existing.ResponseBody)
			return
		}

		origWriter := ec.Response().Writer
		capWriter := &captureResponseWriter{ResponseWriter: origWriter}
		ec.Response().Writer = capWriter

		completed := false
		defer func() {
			ec.Response().Writer = origWriter
			if !completed {
				releaseCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx.Context()), 3*time.Second)
				defer cancel()
				if relErr := store.Release(releaseCtx, principalID, key); relErr != nil {
					log.Error("idempotency release failed", zap.Error(relErr))
				}
			}
		}()

		next(ctx)

		statusCode := capWriter.status
		if statusCode == 0 {
			statusCode = http.StatusOK
		}
		if statusCode >= http.StatusInternalServerError {
			return
		}

		contentType := capWriter.Header().Get("Content-Type")
		if contentType == "" {
			contentType = "application/json"
		}
		capturedHeaders := make(map[string]string)
		for _, name := range replayableHeaders {
			if val := capWriter.Header().Get(name); val != "" {
				capturedHeaders[name] = val
			}
		}

		// Detach request cancellation so a client disconnect after the DB commit
		// cannot fail Complete and mistakenly release the key for duplicate execution.
		completeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx.Context()), 3*time.Second)
		defer cancel()
		if err := store.Complete(completeCtx, principalID, key, StoredResponse{
			StatusCode:  statusCode,
			Body:        capWriter.body.Bytes(),
			ContentType: contentType,
			Headers:     capturedHeaders,
		}); err != nil {
			log.Error("idempotency complete failed", zap.Error(err))
			// Do not release a committed non-5xx mutation: keep lock rather than risk duplicate execution.
			completed = true
			return
		}
		completed = true
	}
}

// normalizeIdempotencyKey trims whitespace and strips optional RFC 9651
// Structured Field double quotes (`Idempotency-Key: "uuid"`) per
// draft-ietf-httpapi-idempotency-key-header while keeping unquoted keys working.
func normalizeIdempotencyKey(raw string) string {
	k := strings.TrimSpace(raw)
	if len(k) >= 2 && k[0] == '"' && k[len(k)-1] == '"' {
		k = strings.TrimSpace(k[1 : len(k)-1])
	}
	return k
}

func hashRequest(method, path string, body []byte) string {
	h := sha256.New()
	_, _ = h.Write([]byte(method))
	_, _ = h.Write([]byte{'\n'})
	_, _ = h.Write([]byte(path))
	_, _ = h.Write([]byte{'\n'})
	_, _ = h.Write(body)
	return hex.EncodeToString(h.Sum(nil))
}

type captureResponseWriter struct {
	http.ResponseWriter
	status int
	body   bytes.Buffer
}

func (w *captureResponseWriter) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *captureResponseWriter) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	_, _ = w.body.Write(p)
	return w.ResponseWriter.Write(p)
}

func (w *captureResponseWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}
