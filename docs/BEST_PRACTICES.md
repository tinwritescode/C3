# Go Web Codebase Best Practices (Libraries, Safe Migrations, OpenAPI 3.1, SoC, DRY & GoLand)

This guide compares common **bad practices** against idiomatic **Go best practices**, with direct references to how `C3` solves each problem.

---

## 0. Don't Reinvent the Wheel (Use Modern, Well-Maintained Libraries)

### Bad Practice #0: Building Infrastructure from Scratch or Using Outdated Tools
- Hand-rolling a custom router on raw `net/http`, custom CORS, panic recovery, JSON logging, or env parsing.
- Using legacy **Swagger 2.0 / `swaggo` comment annotations** that drift out of sync with Go structs.
- Running manual SQL scripts by hand on servers before deployments.

### Best Practice: Modern Battle-Tested Go Stack Behind Clean Seams

| Concern | Recommended Go Library | Alternatives |
|---|---|---|
| **Web Framework** | `github.com/labstack/echo/v4` | `github.com/gin-gonic/gin`, `github.com/go-chi/chi/v5` |
| **OpenAPI 3.1 + Validation + Docs UI** | `github.com/danielgtaylor/huma/v2` + **Scalar UI** (`/docs`) | `oapi-codegen` (spec-first) + Scalar |
| **PostgreSQL Pool** | `github.com/jackc/pgx/v5` (`pgxpool`) | `sqlc` + `pgx/v5`, `gorm.io/gorm` |
| **Auto Startup Migrations** | `github.com/pressly/goose/v3` (`embed.FS` + advisory lock) | `golang-migrate/migrate/v4` |
| **Structured Logging** | `go.uber.org/zap` | `github.com/rs/zerolog` |
| **Config / Env** | `github.com/caarlos0/env/v11` + `joho/godotenv` | `github.com/spf13/viper`, `github.com/knadh/koanf` |
| **UUID** | `github.com/google/uuid` | `github.com/oklog/ulid/v2` |
| **Testing** | `github.com/stretchr/testify` | `github.com/google/go-cmp` |

---

## 1. Safe Database Migrations & Zero-Downtime Schema Removal

### Bad Practice: Dropping Tables/Columns Immediately with Code Changes
If Release N removes Go code **and** runs `DROP TABLE legacy_orders` or `ALTER TABLE notes DROP COLUMN old_field`:
- Running pods from Release N-1 immediately crash during rolling deployment (`ERROR: relation "legacy_orders" does not exist`).
- Rolling back Release N becomes impossible because the table/column is already gone.
- Multiple pods booting at the same time race on running the same migration unless locked.

### Best Practice (Implemented in `C3`): Auto-Migrate with Advisory Locks + Two-Phase Deprecate-before-Drop
1. **Embedded Auto-Migration on Startup (`internal/platform/database/postgres.go`):**
   - `migrations/embed.go` embeds `migrations/*.sql` into the Go binary.
   - On startup, `cmd/api/main.go` calls `database.Migrate(...)` using `goose.NewProvider` + `lock.NewPostgresSessionLocker()` (PostgreSQL session advisory lock) so concurrent replicas never collide.
2. **Two-Phase Removal (Expand–Contract / Deprecate-before-Drop):**
   - **Release N:** Remove Go logic referencing the table/column, keep the DB schema intact, and add a migration marking it deprecated via `COMMENT ON TABLE/COLUMN` + log it in `migrations/DEPRECATED.md`.
   - **Release N+1 (after all environments run Release N cleanly):** Drop the table/column in a separate migration with `-- safe-drop: deprecated-in=<version> confirmed-unused-in-all-envs`.
3. **Automated Guardrail (`internal/platform/database/migration_guard.go`):**
   - `go test ./...` automatically fails if any `-- +goose Up` migration runs `DROP TABLE` or `DROP COLUMN` without referencing an earlier deprecation migration.

---

## 2. Separation of Concerns (SoC) & Layer Separation

### Bad Practice: Fat Handlers or Java-Style Top-Level Layer Folders (`controllers/`, `services/`, `utils/`)
- Fat handlers mix HTTP parsing, business rules, SQL, and error formatting.
- Splitting top-level `controllers/`, `services/`, `models/`, `utils/` causes circular imports and scattered feature changes.

### Best Practice: Strict Layer Separation Pointing Inward
```text
Echo + Huma Request -> Handler (Transport) -> Service (Domain) -> Repository Interface <- PostgresRepository (pgx/v5)
```

- **Transport (`internal/note/handler.go`)**: Typed Huma input/output structs drive validation AND OpenAPI 3.1 automatically; handlers only invoke `Service` and translate domain errors via `mapDomainError`.
- **Domain (`internal/note/service.go`, `model.go`)**: Pure business rules & sentinel errors. **Zero Echo, Huma, `net/http`, or `pgx` imports.**
- **Persistence (`internal/note/repository.go`, `postgres_repository.go`)**: Small `Repository` interface owned by the domain; `MemoryRepository` powers fast unit tests while `PostgresRepository` runs in production — zero changes to `Service` or `Handler`.
- **Composition Root (`cmd/api/main.go`)**: Loads config, builds `zap.Logger`, connects `pgxpool`, runs auto-migrations, wires Echo + Huma + repositories + services + handlers, runs graceful shutdown. **No global singletons (`var DB`, `var Log`).**

---

## 3. DRY (Don't Repeat Yourself) — The Go Way

| Repeated Boilerplate (Bad Practice) | Idiomatic DRY Solution in `C3` |
|---|---|
| Writing request structs + manual validation + separate Swagger comments | Single typed Huma struct (`minLength`, `maxLength`, `format:"uuid"`, `doc`) drives validation, RFC 9457 errors, OpenAPI 3.1 spec, and Scalar docs (`internal/note/handler.go`) |
| Formatting JSON errors and logging 500s in every `if err != nil` | RFC 9457 Problem Details via Huma + `httpserver.InternalError` & `NewErrorHandler` (`internal/platform/httpserver/error_handler.go`) |
| Copy-pasting CORS, panic recovery, request ID, timeout, body limits | Configured once in `httpserver.New()` via Echo's built-in middlewares (`internal/platform/httpserver/server.go`) |
| Running manual SQL migrations per environment | Embedded `migrations.FS` auto-migrated with advisory locks at startup (`internal/platform/database/postgres.go`) |
| Calling `os.Getenv(...)` across packages | Parsed once into typed `config.Config` via `caarlos0/env/v11` (`internal/config/config.go`) |

### When NOT to DRY
Keep **Transport Input/Output Structs** (`createNoteInput`), **Domain Entities** (`note.Note`), and **Database Row Structs** separate. Merging them couples your public OpenAPI contract directly to your database schema.

---

## 4. GoLand IDE Best Practices

1. **Enable `golangci-lint` in GoLand** (*Settings → Go → Linters* → point to `.golangci.yml`): catches unhandled errors (`errcheck`), unclosed HTTP bodies (`bodyclose`), context leaks (`contextcheck`), and error wrapping issues (`errorlint`).
2. **Add `-race` to the default Go Test Run Template**: GoLand runs every test with Go's race detector automatically (including the migration safe-drop guard!).
3. **Connect GoLand's Database Tool Window** to `docker-compose.yml`'s PostgreSQL (`localhost:5432`, db `c3`) to get SQL autocomplete inside `postgres_repository.go` and `migrations/*.sql`.
4. **Use *Go to Implementation* (`Cmd+Option+B` / `Ctrl+Alt+B`)** on `note.Repository` to jump effortlessly between `MemoryRepository` and `PostgresRepository`.
