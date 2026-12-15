# Go Web Codebase Best Practices (Libraries, sqlc, JWT, Safe Migrations, OpenAPI 3.1, SoC, DRY & GoLand)

This guide compares common **bad practices** against idiomatic **Go best practices**, with direct references to how `C3` solves each problem.

---

## 0. Don't Reinvent the Wheel (Use Modern, Well-Maintained Libraries)

### Bad Practice #0: Building Infrastructure from Scratch or Using Outdated Tools
- Hand-rolling a custom router on raw `net/http`, custom CORS, panic recovery, JWT parsing, JSON logging, or env parsing.
- Using legacy **Swagger 2.0 / `swaggo` comment annotations** that drift out of sync with Go structs.
- Hand-writing repetitive `rows.Scan(&a, &b, &c)` loops that only fail at runtime when a column changes.
- Running manual SQL scripts by hand on servers before deployments.

### Best Practice: Modern Battle-Tested Go Stack Behind Clean Seams

| Concern | Recommended Go Library | Alternatives |
|---|---|---|
| **Web Framework** | `github.com/labstack/echo/v4` | `github.com/gin-gonic/gin`, `github.com/go-chi/chi/v5` |
| **OpenAPI 3.1 + Validation + Docs UI** | `github.com/danielgtaylor/huma/v2` + **Scalar UI** (`/docs`) | `oapi-codegen` (spec-first) + Scalar |
| **JWT Authentication** | `github.com/labstack/echo-jwt/v4` + `github.com/golang-jwt/jwt/v5` | OIDC / Ory / Keycloak middleware |
| **PostgreSQL Pool & Type-Safe SQL** | `github.com/jackc/pgx/v5` + **`sqlc`** | `gorm.io/gorm`, `entgo.io/ent` |
| **Auto Startup Migrations** | `github.com/pressly/goose/v3` (`embed.FS` + advisory lock) | `golang-migrate/migrate/v4` |
| **Structured Logging** | `go.uber.org/zap` | `github.com/rs/zerolog` |
| **Config / Env** | `github.com/caarlos0/env/v11` + `joho/godotenv` | `github.com/spf13/viper`, `github.com/knadh/koanf` |
| **UUID** | `github.com/google/uuid` | `github.com/oklog/ulid/v2` |
| **Testing** | `github.com/stretchr/testify` | `github.com/google/go-cmp` |

---

## 1. Safe Database Migrations & Type-Safe SQL (`goose/v3` + `sqlc`)

### Bad Practice: Dropping Tables/Columns Immediately & Unchecked SQL Strings
- Dropping a table or column in the same release that removes Go code crashes running pods from Release N-1 and blocks rollbacks.
- Embedding raw SQL strings with manual `rows.Scan` hides schema typos until runtime.

### Best Practice (Implemented in `C3`):
1. **Embedded Auto-Migration on Startup (`internal/platform/database/postgres.go`):**
   - `migrations/embed.go` embeds `migrations/*.sql` into the Go binary.
   - `cmd/api/main.go` calls `database.Migrate(...)` using `goose.NewProvider` + `lock.NewPostgresSessionLocker()` (PostgreSQL session advisory lock) so concurrent replicas never race.
2. **Two-Phase Removal (Deprecate-before-Drop, `migrations/DEPRECATED.md`):**
   - **Release N:** Remove Go logic referencing the table/column, keep the DB schema intact, and mark it deprecated via `COMMENT ON TABLE/COLUMN`.
   - **Release N+1:** Drop the table/column with `-- safe-drop: deprecated-in=<version> confirmed-unused-in-all-envs`.
   - **Automated CI Guard (`internal/platform/database/migration_guard.go`):** `go test ./...` and `.github/workflows/ci.yml` automatically fail if an unapproved `DROP TABLE` / `DROP COLUMN` appears in `-- +goose Up`.
3. **Compile-Time SQL Type Safety (`sqlc.yaml` + `internal/note/sql/queries.sql`):**
   - `sqlc` reads `migrations/` directly as its schema source of truth (DRY!) and compiles `queries.sql` into `internal/note/notesql/` with `uuid.UUID` and `time.Time` overrides.
   - CI runs `sqlc vet && sqlc diff` on every PR so SQL queries and generated Go code never drift.

---

## 2. Separation of Concerns (SoC) & Layer Separation

### Bad Practice: Fat Handlers or Java-Style Top-Level Layer Folders (`controllers/`, `services/`, `utils/`)
- Fat handlers mix HTTP parsing, JWT verification, business rules, SQL, and error formatting.
- Splitting top-level `controllers/`, `services/`, `models/`, `utils/` causes circular imports and scattered feature changes.

### Best Practice: Strict Layer Separation Pointing Inward
```text
Echo + echo-jwt/v4 + Huma -> Handler (Transport) -> Service (Domain) -> Repository Interface <- PostgresRepository (sqlc + pgx/v5)
```

- **Auth Infrastructure (`internal/platform/auth/`)**: `auth.RequireBearerAuth(srv.API(), tokenManager)` wraps `echo-jwt/v4` and automatically attaches OpenAPI 3.1 `bearerAuth` security metadata to protected route groups. Feature slices like `internal/note` don't even need to import `echo-jwt`!
- **Transport (`internal/note/handler.go`)**: Typed Huma input/output structs drive validation AND OpenAPI 3.1 automatically; handlers only invoke `Service` and translate domain errors via `mapDomainError`.
- **Domain (`internal/note/service.go`, `model.go`)**: Pure business rules & sentinel errors. **Zero Echo, Huma, `net/http`, `jwt`, `notesql`, or `pgx` imports.**
- **Persistence (`internal/note/repository.go`, `postgres_repository.go`)**: Small `Repository` interface owned by the domain; `MemoryRepository` powers fast unit tests while `PostgresRepository` wraps `notesql.Queries` and maps rows to domain `Note` — `sqlc` types never leak out of the persistence adapter.
- **Composition Root (`cmd/api/main.go`)**: Loads config (rejecting default `JWT_SECRET` in production), builds `zap.Logger`, connects `pgxpool`, runs auto-migrations, wires `TokenManager`, Echo + Huma, protected route groups, and feature slices. **No global singletons (`var DB`, `var Log`).**

---

## 3. DRY (Don't Repeat Yourself) — The Go Way

| Repeated Boilerplate (Bad Practice) | Idiomatic DRY Solution in `C3` |
|---|---|
| Writing request structs + manual validation + separate Swagger comments | Single typed Huma struct drives validation, RFC 9457 errors, OpenAPI 3.1 spec, and Scalar docs (`internal/note/handler.go`) |
| Repeating JWT checks in every handler and forgetting OpenAPI `security` tags | `auth.RequireBearerAuth(api, tm)` enforces `echo-jwt/v4` AND appends OpenAPI 3.1 `bearerAuth` in one place (`internal/platform/auth/middleware.go`) |
| Maintaining separate DB schema files for migrations and ORM models | `sqlc.yaml` reads `migrations/` directly as the single schema source of truth |
| Formatting JSON errors and logging 500s in every `if err != nil` | RFC 9457 Problem Details via Huma + `httpserver.InternalError` & `NewErrorHandler` (`internal/platform/httpserver/error_handler.go`) |
| Copy-pasting CORS, panic recovery, request ID, timeout, body limits | Configured once in `httpserver.New()` via Echo's built-in middlewares (`internal/platform/httpserver/server.go`) |
| Calling `os.Getenv(...)` across packages | Parsed once into typed `config.Config` via `caarlos0/env/v11` (`internal/config/config.go`) |

### When NOT to DRY
Keep **Transport Input/Output Structs** (`createNoteInput`), **Domain Entities** (`note.Note`), and **Database Row Structs** (`notesql.Note`) separate. Merging them couples your public OpenAPI contract directly to your database schema.

---

## 4. GoLand IDE & CI Best Practices

1. **Enable `golangci-lint` in GoLand** (*Settings → Go → Linters* → point to `.golangci.yml`): catches unhandled errors (`errcheck`), unclosed HTTP bodies (`bodyclose`), context leaks (`contextcheck`), and error wrapping issues (`errorlint`). Same config runs in `.github/workflows/ci.yml`.
2. **Add `-race` to the default Go Test Run Template**: GoLand runs every test with Go's race detector automatically (including the migration safe-drop guard!).
3. **Connect GoLand's Database Tool Window** to `docker-compose.yml`'s PostgreSQL (`localhost:5432`, db `c3`) to get SQL autocomplete inside `internal/note/sql/queries.sql` and `migrations/*.sql`.
4. **Use *Go to Implementation* (`Cmd+Option+B` / `Ctrl+Alt+B`)** on `note.Repository` to jump effortlessly between `MemoryRepository` and `PostgresRepository`.
