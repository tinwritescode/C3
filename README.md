# C3 — Production-Ready Go Web Architecture (Echo v4, Huma v2, Scalar, JWT, sqlc, PostgreSQL & CI)

**C3** is a clean, idiomatic Go web foundation demonstrating **Separation of Concerns (SoC)**, **Layer Separation**, **DRY**, **Type-Safe SQL (`sqlc`)**, **JWT BearerAuth on Scalar**, **Zero-Downtime Database Migrations**, and **Automated CI** — built on **well-maintained, battle-tested Go libraries** instead of reinventing the wheel.

## Rule #0: Don't Reinvent the Wheel

| Concern | Battle-Tested Library | Why Instead of DIY / Legacy Tools |
|---|---|---|
| **Web Framework & Middleware** | [`labstack/echo/v4`](https://github.com/labstack/echo) | Fast router, battle-tested `RequestID`, `Recover`, `CORS`, `BodyLimit`, `ContextTimeout`, `RequestLogger`, 100% `net/http` compatible |
| **OpenAPI 3.1, Validation & Modern Docs UI** | [`danielgtaylor/huma/v2`](https://huma.rocks) + [**Scalar**](https://scalar.com) | Single source of truth: Go struct tags generate **OpenAPI 3.1** (`/openapi.json`, `/openapi.yaml`), runtime validation, RFC 9457 Problem Details errors, and a modern **Scalar** interactive docs page at `/docs` (no Swagger UI) |
| **JWT Authentication** | [`labstack/echo-jwt/v4`](https://github.com/labstack/echo-jwt) + [`golang-jwt/jwt/v5`](https://github.com/golang-jwt/jwt) | Industry-standard HS256 JWT validation integrated with OpenAPI 3.1 `bearerAuth` so protected routes can be tested directly in Scalar `/docs` |
| **PostgreSQL Driver & Type-Safe SQL** | [`jackc/pgx/v5`](https://github.com/jackc/pgx) + [`sqlc`](https://sqlc.dev) | Compiles SQL queries in `internal/note/sql/queries.sql` against `migrations/` into type-safe Go code (`internal/note/notesql/`) — zero manual `rows.Scan` boilerplate |
| **Auto Startup Migrations** | [`pressly/goose/v3`](https://github.com/pressly/goose) (`embed.FS` + Postgres advisory lock) | Embedded SQL migrations run automatically on server boot — safe across multi-replica rolling deployments |
| **Structured Logging** | [`go.uber.org/zap`](https://github.com/uber-go/zap) | High-performance structured JSON/console logging with dev/prod presets |
| **Configuration** | [`caarlos0/env/v11`](https://github.com/caarlos0/env) + [`joho/godotenv`](https://github.com/joho/godotenv) | Type-safe struct parsing from environment variables (with production guard rejecting default `JWT_SECRET`) |
| **UUIDs** | [`google/uuid`](https://github.com/google/uuid) | RFC-compliant UUID generation & parsing |
| **Test Assertions** | [`stretchr/testify`](https://github.com/stretchr/testify) | Concise, readable `require`/`assert` checks |

## Architecture

```text
C3/
├── .github/workflows/ci.yml         # CI: gofmt, go vet, golangci-lint v2, sqlc vet/diff, Safe-Drop guard, go test -race + Postgres 16, docs build
├── Dockerfile                       # Minimal distroless Go API container (~15MB) for Railway Serverless (c3-api)
├── docker-compose.yml               # Local dev services: PostgreSQL 16 (+ optional Adminer via --profile tools)
├── sqlc.yaml                        # Compiles migrations/ + internal/note/sql/queries.sql -> internal/note/notesql/
├── migrations/
│   ├── embed.go                     # //go:embed *.sql into the binary for automatic startup migrations
│   ├── 00001_create_notes.sql       # Initial notes table + index
│   └── DEPRECATED.md                # Registry & two-phase Deprecate-before-Drop policy
├── cmd/
│   └── api/
│       └── main.go                  # Composition Root ONLY: config -> zap -> Postgres -> auto-migrate -> JWT -> Echo+Huma -> slices
├── internal/
│   ├── config/                      # Typed env config (caarlos0/env + godotenv + prod JWT secret guard)
│   ├── platform/
│   │   ├── logger/                  # Uber Zap factory (dev vs prod)
│   │   ├── auth/                    # golang-jwt/jwt/v5 + echo-jwt/v4 + RequireBearerAuth (DRY OpenAPI 3.1 security + middleware)
│   │   ├── database/
│   │   │   ├── postgres.go          # pgxpool + goose/v3 auto-migrator with Postgres advisory lock
│   │   │   └── migration_guard.go   # Automated test guard blocking unsafe DROP TABLE / DROP COLUMN
│   │   └── httpserver/              # Echo v4 + Huma v2 (OpenAPI 3.1 + Scalar UI + bearerAuth at /docs) + Zap logs
│   └── note/                        # Vertical Feature Slice (strict Layer Separation)
│       ├── sql/queries.sql          # Raw PostgreSQL queries compiled by sqlc
│       ├── notesql/                 # sqlc-generated type-safe pgx/v5 code (DO NOT EDIT)
│       ├── model.go                 # Pure domain entity & sentinel errors (zero HTTP/DB/auth imports)
│       ├── repository.go            # Consumer-owned Repository interface + MemoryRepository (unit tests)
│       ├── postgres_repository.go   # Thin PostgreSQL adapter wrapping notesql.Queries
│       ├── service.go               # Business logic with google/uuid & zap (zero HTTP/SQL imports)
│       └── handler.go               # Thin Huma v2 typed operations (validation + OpenAPI 3.1 + Scalar)
├── web/                             # Interactive Astro Starlight docs app (Phases 1-6, Search, Dark/Light UI)
└── README.md
```

## Safe Schema Removal Rule (Zero-Downtime Deploys)

**Never `DROP TABLE` or `DROP COLUMN` in the same release that removes Go code.**
1. **Release N (Deprecate, don't drop):** Remove all Go reads/writes to the table/column, mark it deprecated with `COMMENT ON TABLE/COLUMN` in a migration, and list it in [migrations/DEPRECATED.md](migrations/DEPRECATED.md). Old instances during rolling deployment or rollback keep working without crashing.
2. **Release N+1 (Drop later):** After every environment runs Release N safely, add a cleanup migration with:
   ```sql
   -- +goose Up
   -- safe-drop: deprecated-in=<earlier-version> confirmed-unused-in-all-envs
   DROP TABLE IF EXISTS legacy_table;
   ```
3. **Automated Guard:** `go test ./...` and `.github/workflows/ci.yml` run `database.ValidateMigrations(migrations.FS)` and automatically **fail CI/tests** if any `-- +goose Up` migration attempts an unapproved `DROP TABLE` or `DROP COLUMN`.

## Quick Start

### 1. Start local PostgreSQL via Docker Compose

```bash
cp .env.example .env
make up            # Starts PostgreSQL 16 (or: make db-tools to also start Adminer on :8081)
```

### 2. Run the API server (auto-migrates on startup)

```bash
make run
```

### 3. Test JWT Auth directly inside Scalar `/docs`

1. Open **Scalar Docs UI** at http://localhost:8080/docs (OpenAPI 3.1 spec at `/openapi.json` and `/openapi.yaml`).
2. Run **`POST /api/v1/auth/token`** with the pre-filled dev example (`demo` / `demo1234`) to receive an `access_token`.
3. Paste `access_token` into Scalar's **`bearerAuth`** Authentication box.
4. Test **`GET /api/v1/auth/me`** and all protected **`/api/v1/notes`** endpoints directly from Scalar!

### 4. Open the Interactive Docs & Learning Phases App

Instead of reading raw Markdown files, launch the built-in **Astro Starlight** docs frontend (`docs.page`-style sidebar, search, dark/light theme, and interactive Phase 1–6 guides):

```bash
pnpm --dir web install   # First time only
make docs                # Opens http://localhost:4321
```

### 5. Regenerate SQL code & run checks locally

```bash
make sqlc-gen      # Regenerate internal/note/notesql after changing migrations/ or queries.sql
make ci            # Runs go vet, golangci-lint, sqlc vet/diff, go test -race, and docs-build

# Include real PostgreSQL integration test (same as GitHub Actions CI)
TEST_DATABASE_URL="postgres://postgres:postgres@localhost:5432/c3?sslmode=disable" go test -race -v ./...
```

## Railway Serverless Deployment (2-Service Architecture)

C3 deploys as **two separate low-cost Railway Serverless services** (plus Railway PostgreSQL), all with `sleepApplication: true` so idle containers sleep to `$0`:

- **`c3-api`** (`Dockerfile`): ~15 MB distroless Go API + Scalar `/docs` + auto-migrations, configured with `DB_MIN_CONNS=0` and `DB_MAX_CONN_IDLE_TIME=2m` so idle connections close cleanly and let Railway Serverless sleep.
- **`c3-docs`** (`web/Dockerfile` + `web/Caddyfile`): Astro Starlight interactive learning docs served by Caddy (~5 MB RAM), linked to `c3-api`'s Scalar `/docs` via `PUBLIC_API_URL`.

## Further Reading

- Run `make docs` (in [`web/`](web/)) for the interactive **Phases 1–6 Learning Roadmap**, **Architecture & SoC**, **Best Practices & GoLand Setup**, and **Safe Schema Migrations** guides.
- [migrations/DEPRECATED.md](migrations/DEPRECATED.md) — Live two-phase Deprecate-before-Drop registry.
