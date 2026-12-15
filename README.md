# C3 — Production-Ready Go Web Architecture (SoC, Layer Separation, DRY & OpenAPI 3.1)

**C3** is a clean, idiomatic Go web foundation demonstrating **Separation of Concerns (SoC)**, **Layer Separation**, and **DRY** — built on **well-maintained, battle-tested Go libraries** with **OpenAPI 3.1 + Scalar UI** (no legacy Swagger).

## Rule #0: Don't Reinvent the Wheel

Writing your own HTTP router, logger, CORS handler, panic recovery, env parser, or OpenAPI comment generator wastes time and introduces bugs. Instead, C3 composes proven, widely adopted libraries behind clean internal seams:

| Concern | Battle-Tested Library | Why Instead of DIY / Legacy Tools |
|---|---|---|
| **Web Framework & Middleware** | [`labstack/echo/v4`](https://github.com/labstack/echo) | Fast router, battle-tested `RequestID`, `Recover`, `CORS`, `BodyLimit`, `ContextTimeout`, `RequestLogger`, 100% `net/http` compatible |
| **OpenAPI 3.1, Validation & Modern Docs UI** | [`danielgtaylor/huma/v2`](https://huma.rocks) + [**Scalar**](https://scalar.com) | Single source of truth: Go struct tags generate **OpenAPI 3.1** (`/openapi.json`, `/openapi.yaml`), runtime JSON Schema validation, RFC 9457 Problem Details errors, and a modern **Scalar** interactive docs page at `/docs` — zero Swagger UI or comment annotations |
| **Structured Logging** | [`go.uber.org/zap`](https://github.com/uber-go/zap) | High-performance structured JSON/console logging with dev/prod presets |
| **Configuration** | [`caarlos0/env/v11`](https://github.com/caarlos0/env) + [`joho/godotenv`](https://github.com/joho/godotenv) | Type-safe struct parsing from environment variables with defaults |
| **UUIDs** | [`google/uuid`](https://github.com/google/uuid) | RFC-compliant UUID generation & parsing |
| **Test Assertions** | [`stretchr/testify`](https://github.com/stretchr/testify) | Concise, readable `require`/`assert` checks |

## Architecture

```text
C3/
├── cmd/
│   └── api/
│       └── main.go                  # Composition Root ONLY (wires config, zap, Echo+Huma, feature slices)
├── internal/
│   ├── config/
│   │   └── config.go                # Typed env config via caarlos0/env + godotenv
│   ├── platform/                    # Thin infrastructure adapters wrapping external libraries
│   │   ├── logger/logger.go         # Uber Zap factory (dev vs prod)
│   │   └── httpserver/
│   │       ├── server.go            # Echo v4 + Huma v2 (OpenAPI 3.1 + Scalar UI at /docs) + Zap logs + graceful shutdown
│   │       └── error_handler.go     # RFC 9457 Problem Details error handling + safe 500 masking
│   └── note/                        # Vertical Feature Slice (strict Layer Separation)
│       ├── model.go                 # Pure domain entity & sentinel errors (zero HTTP/Huma/Echo imports)
│       ├── repository.go            # Consumer-owned Repository interface + swappable adapter
│       ├── service.go               # Business logic with google/uuid & zap (zero HTTP imports)
│       ├── handler.go               # Thin Huma v2 typed operations (drives validation + OpenAPI 3.1)
│       ├── service_test.go          # Pure domain tests (no HTTP, testify)
│       └── handler_test.go          # HTTP & OpenAPI integration tests (httptest + testify)
└── docs/
    ├── LEARNING_PLAN.md             # 6-phase roadmap to master Go web architecture
    └── BEST_PRACTICES.md            # Bad Practice vs Best Practice (Libraries, SoC, DRY, GoLand)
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

Open the modern **Scalar** interactive OpenAPI 3.1 docs page in your browser:

- **Interactive Docs (Scalar UI):** http://localhost:8080/docs
- **OpenAPI 3.1 JSON Spec:** http://localhost:8080/openapi.json
- **OpenAPI 3.1 YAML Spec:** http://localhost:8080/openapi.yaml

Try the endpoints with `curl`:

```bash
# Health check
curl -s http://localhost:8080/healthz | jq

# Create a note (validated automatically against OpenAPI 3.1 schema)
curl -s -X POST http://localhost:8080/api/v1/notes \
  -H "Content-Type: application/json" \
  -d '{"title":"Master Go SoC","body":"Use Echo + Huma + Scalar + Zap behind clean seams."}' | jq

# Trigger RFC 9457 422 validation error (empty title)
curl -s -X POST http://localhost:8080/api/v1/notes \
  -H "Content-Type: application/json" \
  -d '{"title":""}' | jq

# List notes
curl -s http://localhost:8080/api/v1/notes | jq
```

## Further Reading

- [docs/BEST_PRACTICES.md](docs/BEST_PRACTICES.md) — Bad Practice vs. Best Practice for Don't-Reinvent-the-Wheel, OpenAPI 3.1 + Scalar, SoC, Layer Separation, DRY, and GoLand.
- [docs/LEARNING_PLAN.md](docs/LEARNING_PLAN.md) — 6-phase step-by-step plan to learn production Go backend engineering.
