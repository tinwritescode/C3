# Learning Plan: Building Production Go Web Backends (C3)

This 6-phase plan teaches you how to build clean, scalable Go web services using **modern, battle-tested Go libraries** (Echo v4, Huma v2, Scalar OpenAPI 3.1, `echo-jwt/v4`, `sqlc`, PostgreSQL `pgx/v5`, `goose/v3`, Zap, Testify) while mastering **Separation of Concerns (SoC)**, **Layer Separation**, **DRY**, **Zero-Downtime Migrations**, and **CI Automation**.

---

## Phase 1: Project Layout, Typed Config & Structured Logging (Days 1–2)
**Goal:** Stop scattering `os.Getenv` and `fmt.Println` across your codebase.

- Learn standard Go project layout: `cmd/<app>/main.go` (Composition Root) vs. `internal/` (compiler-enforced encapsulation).
- Use `caarlos0/env/v11` + `joho/godotenv` to load strongly-typed configuration once at startup, with fail-fast production guards (e.g., rejecting the default `JWT_SECRET` in production).
- Configure `go.uber.org/zap` with dev vs. production presets and inject `*zap.Logger` explicitly (no global logger).
- **Study in C3:** `internal/config/config.go`, `internal/platform/logger/logger.go`, `cmd/api/main.go`.
- **Exercise:** Add a `LOG_LEVEL` env field to `config.Config` and pass it into `logger.New`.

## Phase 2: Echo v4 Server Setup, Built-in Middleware & Graceful Shutdown (Days 3–4)
**Goal:** Wire cross-cutting concerns once using Echo's well-maintained middleware stack.

- Wire Echo's built-in `RequestID`, `RequestLoggerWithConfig` (bridged to Zap), `RecoverWithConfig` (bridged to Zap), `BodyLimit`, `CORS`, and `ContextTimeout`.
- Configure `http.Server` timeouts and graceful shutdown via `signal.NotifyContext` + `context.WithoutCancel(ctx)` + `srv.Shutdown(shutdownCtx)`.
- **Study in C3:** `internal/platform/httpserver/server.go`, `internal/platform/httpserver/server_test.go`.
- **Exercise:** Add Echo's built-in `middleware.RateLimiter` to `httpserver.New` and test HTTP `429 Too Many Requests`.

## Phase 3: OpenAPI 3.1, Scalar UI & JWT BearerAuth (Days 5–6)
**Goal:** Never maintain separate Swagger comments, validation code, or duplicate auth annotations again.

- Attach Huma v2 to Echo v4 using `humaecho.NewV4(e, humaCfg)` with `humaCfg.DocsRenderer = huma.DocsRendererScalar` and `components.securitySchemes.bearerAuth`.
- Use `auth.RequireBearerAuth(srv.API(), tokenManager)` to enforce `echo-jwt/v4` + `golang-jwt/jwt/v5` AND emit OpenAPI 3.1 `security` metadata from a single place (DRY).
- Test the complete auth loop live in Scalar `/docs`: call `POST /api/v1/auth/token`, paste the JWT into `bearerAuth`, then call `GET /api/v1/auth/me` and `/api/v1/notes`.
- **Study in C3:** `internal/platform/auth/`, `internal/platform/httpserver/server.go`, `internal/note/handler.go`.
- **Exercise:** Add pagination query parameters (`limit`, `offset`) to `list-notes` using Huma `query:"..."` tags and inspect the updated Scalar UI at `/docs`.

## Phase 4: Vertical Slices & Strict Layer Separation (Days 7–9)
**Goal:** Keep business logic 100% independent of Echo, Huma, JWT, HTTP, `sqlc`, and `pgx`.

- Structure each feature in `internal/<feature>/` with clear roles:
  1. `model.go` — Pure domain structs & sentinel errors
  2. `repository.go` — Consumer-owned persistence interface + in-memory fake for fast tests
  3. `sql/queries.sql` + `notesql/` — SQL compiled by `sqlc` into type-safe Go code
  4. `postgres_repository.go` — Thin PostgreSQL adapter wrapping `notesql.Queries`
  5. `service.go` — Business rules, `google/uuid`, structured logging (**zero HTTP/SQL/JWT imports**)
  6. `handler.go` — Thin Huma v2 transport adapter mapping DTOs & domain errors
- **Study in C3:** `internal/note/`, `sqlc.yaml`.
- **Exercise:** Add a second vertical slice `internal/project/` with its own `00002_create_projects.sql` migration, `sqlc` queries, and mount it under `protectedAPI`.

## Phase 5: PostgreSQL, Local Docker Compose & Safe Auto-Migrations (Days 10–12)
**Goal:** Run reliable, zero-downtime database migrations across every environment.

- Run local dependencies via `docker-compose.yml` (`make up` / `make db-tools`).
- Embed SQL migrations (`migrations/embed.go`) and auto-run them at server startup with `pressly/goose/v3` + PostgreSQL session advisory locks (`lock.NewPostgresSessionLocker()`).
- Practice the **two-phase Deprecate-before-Drop** rule (`migrations/DEPRECATED.md`):
  1. Release N: remove Go code, keep DB table/column, mark deprecated with `COMMENT ON`.
  2. Release N+1: drop physically with `-- safe-drop: deprecated-in=<version> confirmed-unused-in-all-envs`.
- **Study in C3:** `docker-compose.yml`, `migrations/`, `internal/platform/database/`.
- **Exercise:** Try adding a migration with an unguarded `DROP TABLE` and run `go test ./...` to see `migration_guard_test.go` block it automatically.

## Phase 6: Testing with `testify`, Linting & GitHub Actions CI (Days 13–14+)
**Goal:** Ship with confidence in GoLand and automated pull-request CI.

- Unit-test pure domain logic without HTTP/DB (`service_test.go`), test JWT + OpenAPI + Scalar (`auth_test.go`, `handler_test.go`), and test real PostgreSQL migrations + `sqlc` queries (`postgres_repository_test.go`).
- Run `make ci` locally (`go vet`, `golangci-lint`, `sqlc vet && sqlc diff`, `go test -race`) — matching `.github/workflows/ci.yml`.
- Next production upgrades: role-based authorization (`Principal.Role`), refresh token rotation, and OpenTelemetry (`otelecho` + `otelpgx`).
