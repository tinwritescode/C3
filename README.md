# C3 — Clean, Idiomatic Go Web Framework

**C3** is a lightweight, zero-dependency Go web framework built on the Go standard library (`net/http`, `log/slog`, `context`) to demonstrate **Separation of Concerns (SoC)**, **Layer Separation**, and **DRY** in idiomatic Go.

## Why C3?

Many developers coming to Go from OOP frameworks (Spring Boot, NestJS, Laravel) either:
1. Cram routing, validation, business logic, and SQL into a single fat HTTP handler, **or**
2. Over-engineer dozens of shallow pass-through packages (`controllers/`, `services/`, `utils/`, `common/`) with global singletons.

C3 demonstrates the idiomatic Go middle ground: **deep modules with small interfaces, clear seams, compiler-enforced encapsulation (`internal/`), and explicit dependency injection**.

## Architecture

```text
C3/
├── app.go                  # Public framework facade (implements http.Handler)
├── context.go              # Request/response helper wrapping net/http cleanly
├── handler.go              # HandlerFunc (returns error), Middleware, Chain
├── group.go                # DRY route prefixes & scoped middleware groups
├── codec.go                # Single JSON decoding/encoding/validation seam
├── errors.go               # Structured HTTPError + centralized DefaultErrorHandler
├── options.go              # Functional Options (explicit DI, no globals)
├── server.go               # Graceful shutdown & safe server timeouts
├── internal/
│   └── router/             # Encapsulated generic segment-trie router
├── middleware/             # Composable cross-cutting concerns (DRY)
│   ├── requestid.go        # X-Request-ID propagation via typed context key
│   ├── logger.go           # Structured slog access logging
│   ├── recover.go          # Panic recovery -> structured 500 JSON
│   ├── cors.go             # Configurable CORS + preflight handling
│   └── timeout.go          # Request context deadline propagation
├── examples/
│   └── notes-api/          # Full layered example app built on C3
│       ├── cmd/server/     # Composition root ONLY (main.go)
│       └── internal/note/  # Transport (handler) -> Domain (service/model) -> Persistence (repository)
└── docs/
    ├── LEARNING_PLAN.md    # 6-phase roadmap to learn & build a Go web framework
    └── BEST_PRACTICES.md   # Bad Practice vs Best Practice (SoC, DRY, GoLand)
```

## Quick Start

### Run the full test suite (with race detector)

```bash
go test -race -v ./...
```

### Run the example Notes API

```bash
go run ./examples/notes-api/cmd/server
```

Try it with `curl`:

```bash
# Create a note
curl -s -X POST http://localhost:8080/api/v1/notes \
  -H "Content-Type: application/json" \
  -d '{"title":"Master Go SoC","body":"Keep handlers thin and domain pure."}' | jq

# List notes
curl -s http://localhost:8080/api/v1/notes | jq

# Health check
curl -s http://localhost:8080/healthz | jq
```

## Minimal Framework Usage

```go
package main

import (
	"net/http"

	"github.com/tinwritescode/C3"
	"github.com/tinwritescode/C3/middleware"
)

func main() {
	app := c3.New()
	app.Use(
		middleware.RequestID(),
		middleware.Logger(),
		middleware.Recover(),
	)

	api := app.Group("/api/v1")
	api.GET("/hello/:name", func(c *c3.Context) error {
		return c.JSON(http.StatusOK, map[string]string{
			"message": "Hello, " + c.Param("name"),
		})
	})

	_ = app.ListenAndServe(":8080")
}
```

## Further Reading

- [docs/LEARNING_PLAN.md](docs/LEARNING_PLAN.md) — Step-by-step plan to learn how to design and build a web framework in Go.
- [docs/BEST_PRACTICES.md](docs/BEST_PRACTICES.md) — Common bad practices vs. idiomatic Go best practices for SoC, Layer Separation, DRY, and GoLand setup.
