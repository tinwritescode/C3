# Learning Plan: Building a Production-Grade Go Web Framework (C3)

This 6-phase plan walks you from Go's `net/http` fundamentals to a clean, well-tested web framework and layered API application. Each phase maps directly to code inside this repository so you can read, delete, and re-implement each piece yourself.

---

## Phase 1: Master `net/http` Primitives First (Days 1–2)
**Goal:** Understand what Go already gives you before wrapping anything.

- Study `http.Handler`, `http.HandlerFunc`, `http.Request`, `http.ResponseWriter`, and `context.Context`.
- Learn why `http.Server` defaults have **no timeouts** (Slowloris vulnerability) and how `context.WithTimeout` + `signal.NotifyContext` enable graceful shutdown.
- **Read in C3:** `server.go`, `options.go`.
- **Exercise:** Write a tiny `net/http` server with graceful shutdown and test it with `net.Listen("tcp", "127.0.0.1:0")` + `context.WithCancel`.

## Phase 2: Design a Decoupled Router in `internal/` (Days 3–5)
**Goal:** Practice SoC by isolating path matching from HTTP concerns.

- Learn trie / radix-tree routing: static segments vs. `:param` vs. `*wildcard`, precedence rules, and `404 Not Found` vs. `405 Method Not Allowed` (`Allow` header).
- Use Go generics (`Router[H any]`) so the router has zero dependency on the framework package.
- Put it under `internal/router/` so external consumers cannot depend on internal tree nodes.
- **Read in C3:** `internal/router/router.go`, `internal/router/router_test.go`.
- **Exercise:** Add support for regex constraints or route-conflict diagnostics, and write table-driven tests covering every branch.

## Phase 3: Build the Core Pipeline — `Context`, Errors, Codec & Groups (Days 6–8)
**Goal:** Eliminate handler boilerplate (DRY) without hiding `net/http`.

- Design `HandlerFunc func(*Context) error` so handlers return errors instead of formatting JSON errors repeatedly.
- Create a single `ErrorHandler` (`errors.go`) that preserves safe `4xx` messages while logging and masking internal `5xx` causes.
- Centralize request decoding (`MaxBytesReader`, `DisallowUnknownFields`, trailing-token check, `Validatable`) behind a `Codec` interface (`codec.go`).
- Add `Group` (`group.go`) for shared prefixes and scoped middleware.
- **Read in C3:** `app.go`, `context.go`, `handler.go`, `errors.go`, `codec.go`, `group.go`, `app_test.go`.
- **Exercise:** Implement a custom `XMLCodec` or custom `ErrorHandler` via `c3.WithCodec` / `c3.WithErrorHandler` without modifying any core file.

## Phase 4: Composable Middleware for Cross-Cutting Concerns (Days 9–10)
**Goal:** Keep transport handlers laser-focused by moving cross-cutting logic into composable wrappers.

- Understand onion execution order: `Chain(final, m1, m2)` runs `m1 -> m2 -> final -> m2 -> m1`.
- Learn why `context.WithValue` must use unexported struct keys (`type requestIDKey struct{}`).
- Wrap `http.ResponseWriter` (with `Unwrap()` for `http.ResponseController`) to capture response status codes accurately for logging.
- **Read in C3:** `middleware/*.go`, `middleware/middleware_test.go`.
- **Exercise:** Add a `BearerAuth(validator)` or in-memory `RateLimit(rps)` middleware in `middleware/` and test it with `httptest`.

## Phase 5: Build a Layered Application on Top of Your Framework (Days 11–13)
**Goal:** Practice real-world Layer Separation (`Transport -> Domain -> Persistence`).

- Keep `model.go` and `service.go` 100% free of `net/http` and `c3` imports.
- Define small persistence interfaces (`Repository`) at the domain seam; inject concrete adapters in `cmd/server/main.go`.
- Test domain rules without HTTP (`service_test.go`) and test HTTP transport end-to-end with `httptest` (`handler_test.go`).
- **Read in C3:** `examples/notes-api/`.
- **Exercise:** Implement a `PostgresRepository` or `SQLiteRepository` adapter satisfying `note.Repository` and swap it in `cmd/server/main.go` — notice that `service.go` and `handler.go` need **zero** edits.

## Phase 6: Hardening, Benchmarking & Tooling (Days 14+)
**Goal:** Make your codebase maintainable at scale.

- Run `go test -race -cover ./...` and `go vet ./...`.
- Write router benchmarks (`BenchmarkRouterMatch`) with `go test -bench=. -benchmem ./internal/router` and inspect allocations (`allocs/op`).
- Set up `golangci-lint` (`.golangci.yml`) and GoLand inspections.
- **Exercise:** Reduce heap allocations in `internal/router` by pooling `params` slices or using a compact radix tree, while keeping `router_test.go` green without changing `c3`'s public API!
