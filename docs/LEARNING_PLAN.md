# Learning Plan: Building Production Go Web Backends (C3)

This 6-phase plan teaches you how to build clean, scalable Go web services using **battle-tested Go libraries** (Echo, Zap, Validator, Env, Testify, Postgres/sqlc) while mastering **Separation of Concerns (SoC)**, **Layer Separation**, and **DRY**.

---

## Phase 1: Project Layout, Typed Config & Structured Logging (Days 1–2)
**Goal:** Stop scattering `os.Getenv` and `fmt.Println` across your codebase.

- Learn standard Go project layout: `cmd/<app>/main.go` (Composition Root) vs. `internal/` (compiler-enforced encapsulation).
- Use `caarlos0/env/v11` + `joho/godotenv` to load strongly-typed configuration once at startup.
- Configure `go.uber.org/zap` with dev vs. production presets and inject `*zap.Logger` explicitly (no global logger).
- **Study in C3:** `internal/config/config.go`, `internal/platform/logger/logger.go`, `cmd/api/main.go`.
- **Exercise:** Add a `LOG_LEVEL` env field to `config.Config` and pass it into `logger.New`.

## Phase 2: Echo v4 Server Setup, Built-in Middleware & Graceful Shutdown (Days 3–4)
**Goal:** Wire cross-cutting concerns once using Echo's well-maintained middleware stack.

- Learn why Echo v4 (`func(echo.Context) error`) promotes cleaner error handling than raw `http.HandlerFunc`.
- Wire Echo's built-in `RequestID`, `RequestLoggerWithConfig` (bridged to Zap), `Recover`, `BodyLimit`, `CORS`, and `ContextTimeout`.
- Configure `http.Server` timeouts and graceful shutdown via `signal.NotifyContext` + `srv.Shutdown(ctx)`.
- **Study in C3:** `internal/platform/httpserver/server.go`, `internal/platform/httpserver/server_test.go`.
- **Exercise:** Add Echo's built-in `middleware.RateLimiter` to `httpserver.New` and write a test verifying HTTP `429 Too Many Requests`.

## Phase 3: DRY Request Binding, Validation & Centralized Error Handling (Days 5–6)
**Goal:** Eliminate repeated boilerplate in every HTTP handler.

- Integrate `go-playground/validator/v10` as `echo.Validator` with JSON tag field names.
- Use a single generic helper `httpserver.BindAndValidate[T](c)` so every handler validates inputs in one line.
- Build ONE centralized `echo.HTTPErrorHandler` that handles validation errors (`422`), Echo/API errors (`4xx`), and safely masks unexpected `5xx` errors while logging them with Zap.
- **Study in C3:** `internal/platform/validator/validator.go`, `internal/platform/httpserver/bind.go`, `internal/platform/httpserver/error_handler.go`.
- **Exercise:** Add a custom validation rule (e.g., `notblank` rejecting whitespace-only strings) in `internal/platform/validator/validator.go`.

## Phase 4: Vertical Slices & Strict Layer Separation (Days 7–9)
**Goal:** Keep business logic 100% independent of Echo, HTTP, and database drivers.

- Structure each feature in `internal/<feature>/` with four clear roles:
  1. `model.go` — Pure domain structs & sentinel errors
  2. `repository.go` — Consumer-owned persistence interface + adapter
  3. `service.go` — Business rules, `google/uuid`, structured logging (**zero HTTP imports**)
  4. `handler.go` — Thin Echo transport adapter mapping DTOs & domain errors
- **Study in C3:** `internal/note/`.
- **Exercise:** Add a second vertical slice `internal/user/` (Create/Get/List) wired into `cmd/api/main.go` under `/api/v1/users`.

## Phase 5: Real Database Persistence (`pgx` + `sqlc` + `goose`) (Days 10–12)
**Goal:** Prove your Layer Separation seam works in production.

- Add PostgreSQL using `github.com/jackc/pgx/v5/pgxpool`, migrations via `pressly/goose/v3`, and type-safe SQL queries via `sqlc` (or `gorm.io/gorm`).
- Implement `PostgresRepository` satisfying `note.Repository`.
- Swap `note.NewMemoryRepository()` for `note.NewPostgresRepository(pool)` in `cmd/api/main.go` — verify `service.go` and `handler.go` require **zero edits**.

## Phase 6: Testing with `testify`, Linting & Observability (Days 13–14+)
**Goal:** Ship with confidence in GoLand and CI.

- Unit-test pure domain logic without HTTP (`service_test.go`) and test HTTP endpoints end-to-end with `httptest` + `testify/require` (`handler_test.go`).
- Run `go test -race -cover ./...` and `golangci-lint run ./...` (configured in `.golangci.yml` for GoLand).
- Next production upgrades: JWT auth middleware (`echo-jwt/v4`), OpenAPI docs (`swaggo/echo-swagger` or `oapi-codegen`), and OpenTelemetry (`otelecho`).
