# C3 — Production-Ready Go Web Architecture (SoC, Layer Separation & DRY)

**C3** is a clean, idiomatic Go web foundation demonstrating **Separation of Concerns (SoC)**, **Layer Separation**, and **DRY** — built on **well-maintained, battle-tested Go libraries** instead of reinventing the wheel.

## Rule #0: Don't Reinvent the Wheel

Writing your own HTTP router, logger, CORS handler, panic recovery, env parser, or validator wastes time and introduces subtle production bugs. Instead, C3 composes proven, widely adopted libraries behind clean internal seams:

| Concern | Battle-Tested Library | Why Instead of DIY |
|---|---|---|
| **Web Framework & Middleware** | [`labstack/echo/v4`](https://github.com/labstack/echo) | Fast radix router, `func(echo.Context) error` handlers, built-in `RequestID`, `Recover`, `CORS`, `BodyLimit`, `ContextTimeout`, `RequestLogger`, 100% `net/http` compatible |
| **Structured Logging** | [`go.uber.org/zap`](https://github.com/uber-go/zap) | High-performance structured JSON/console logging with dev/prod presets |
| **Request Validation** | [`go-playground/validator/v10`](https://github.com/go-playground/validator) | Declarative struct-tag validation (`validate:"required,min=1,max=120"`) mapped to JSON field names |
| **Configuration** | [`caarlos0/env/v11`](https://github.com/caarlos0/env) + [`joho/godotenv`](https://github.com/joho/godotenv) | Type-safe struct parsing from environment variables with defaults — no scattered `os.Getenv` |
| **UUIDs** | [`google/uuid`](https://github.com/google/uuid) | RFC-compliant UUID generation & parsing |
| **Test Assertions** | [`stretchr/testify`](https://github.com/stretchr/testify) | Concise, readable `require`/`assert` checks |

## Architecture

```text
C3/
├── cmd/
│   └── api/
│       └── main.go                  # Composition Root ONLY (wires config, zap, Echo, feature slices)
├── internal/
│   ├── config/
│   │   └── config.go                # Typed env config via caarlos0/env + godotenv
│   ├── platform/                    # Thin infrastructure adapters wrapping external libraries
│   │   ├── logger/logger.go         # Uber Zap factory (dev vs prod)
│   │   ├── validator/validator.go   # go-playground/validator adapter for Echo
│   │   └── httpserver/
│   │       ├── server.go            # Echo v4 + built-in middlewares + Zap access logs + graceful shutdown
│   │       ├── error_handler.go     # Single centralized Echo HTTPErrorHandler (DRY)
│   │       └── bind.go              # Single generic BindAndValidate[T] helper (DRY)
│   └── note/                        # Vertical Feature Slice (strict Layer Separation)
│       ├── model.go                 # Pure domain entity & sentinel errors (zero Echo/HTTP imports)
│       ├── repository.go            # Consumer-owned Repository interface + swappable adapter
│       ├── service.go               # Business logic with google/uuid & zap (zero HTTP imports)
│       ├── handler.go               # Thin Echo transport handler
│       ├── service_test.go          # Pure domain tests (no HTTP, testify)
│       └── handler_test.go          # HTTP integration tests (Echo + httptest + testify)
└── docs/
    ├── LEARNING_PLAN.md             # 6-phase roadmap to master Go web architecture
    └── BEST_PRACTICES.md            # Bad Practice vs Best Practice (SoC, DRY, Libraries, GoLand)
```

## Quick Start

### Run tests (with race detector)

```bash
go test -race -v ./...
```

### Run the API server

```bash
cp .env.example .env
go run ./cmd/api
```

Try it with `curl`:

```bash
# Health check
curl -s http://localhost:8080/healthz | jq

# Create a note (validated automatically by go-playground/validator)
curl -s -X POST http://localhost:8080/api/v1/notes \
  -H "Content-Type: application/json" \
  -d '{"title":"Master Go SoC","body":"Use battle-tested libraries behind clean seams."}' | jq

# Trigger 422 validation error (empty title)
curl -s -X POST http://localhost:8080/api/v1/notes \
  -H "Content-Type: application/json" \
  -d '{"title":""}' | jq

# List notes
curl -s http://localhost:8080/api/v1/notes | jq
```

## Further Reading

- [docs/BEST_PRACTICES.md](docs/BEST_PRACTICES.md) — Bad Practice vs. Best Practice for Don't-Reinvent-the-Wheel, SoC, Layer Separation, DRY, and GoLand.
- [docs/LEARNING_PLAN.md](docs/LEARNING_PLAN.md) — 6-phase step-by-step plan to learn production Go backend engineering.
