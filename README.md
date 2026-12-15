# C3 — Production-Ready Go Web Architecture (Echo v4, Huma v2, Scalar, PostgreSQL & Safe Migrations)

**C3** is a clean, idiomatic Go web foundation demonstrating **Separation of Concerns (SoC)**, **Layer Separation**, **DRY**, and **Zero-Downtime Database Migrations** — built on **well-maintained, battle-tested Go libraries** instead of reinventing the wheel.

## Rule #0: Don't Reinvent the Wheel

| Concern | Battle-Tested Library | Why Instead of DIY / Legacy Tools |
|---|---|---|
| **Web Framework & Middleware** | [`labstack/echo/v4`](https://github.com/labstack/echo) | Fast router, battle-tested `RequestID`, `Recover`, `CORS`, `BodyLimit`, `ContextTimeout`, `RequestLogger`, 100% `net/http` compatible |
| **OpenAPI 3.1, Validation & Modern Docs UI** | [`danielgtaylor/huma/v2`](https://huma.rocks) + [**Scalar**](https://scalar.com) | Single source of truth: Go struct tags generate **OpenAPI 3.1** (`/openapi.json`, `/openapi.yaml`), runtime validation, RFC 9457 Problem Details errors, and a modern **Scalar** interactive docs page at `/docs` (no Swagger UI) |
| **PostgreSQL Driver & Pool** | [`jackc/pgx/v5`](https://github.com/jackc/pgx) (`pgxpool`) | High-performance native PostgreSQL driver and connection pool |
| **Auto Startup Migrations** | [`pressly/goose/v3`](https://github.com/pressly/goose) (`embed.FS` + Postgres advisory lock) | Embedded SQL migrations run automatically on server boot — safe across multi-replica rolling deployments |
| **Structured Logging** | [`go.uber.org/zap`](https://github.com/uber-go/zap) | High-performance structured JSON/console logging with dev/prod presets |
| **Configuration** | [`caarlos0/env/v11`](https://github.com/caarlos0/env) + [`joho/godotenv`](https://github.com/joho/godotenv) | Type-safe struct parsing from environment variables with defaults |
| **UUIDs** | [`google/uuid`](https://github.com/google/uuid) | RFC-compliant UUID generation & parsing |
| **Test Assertions** | [`stretchr/testify`](https://github.com/stretchr/testify) | Concise, readable `require`/`assert` checks |

## Architecture

```text
C3/
├── docker-compose.yml               # Local dev services: PostgreSQL 16 (+ optional Adminer via --profile tools)
├── migrations/
│   ├── embed.go                     # //go:embed *.sql into the binary for automatic startup migrations
│   ├── 00001_create_notes.sql       # Initial notes table + index
│   └── DEPRECATED.md                # Registry & two-phase Deprecate-before-Drop policy
├── cmd/
│   └── api/
│       └── main.go                  # Composition Root ONLY: config -> zap -> Postgres -> auto-migrate -> Echo+Huma -> slices
├── internal/
│   ├── config/                      # Typed env config (caarlos0/env + godotenv)
│   ├── platform/
│   │   ├── logger/                  # Uber Zap factory (dev vs prod)
│   │   ├── database/
│   │   │   ├── postgres.go          # pgxpool + goose/v3 auto-migrator with Postgres advisory lock
│   │   │   └── migration_guard.go   # Automated test guard blocking unsafe DROP TABLE / DROP COLUMN
│   │   └── httpserver/              # Echo v4 + Huma v2 (OpenAPI 3.1 + Scalar UI at /docs) + Zap logs
│   └── note/                        # Vertical Feature Slice (strict Layer Separation)
│       ├── model.go                 # Pure domain entity & sentinel errors (zero HTTP/DB imports)
│       ├── repository.go            # Consumer-owned Repository interface + MemoryRepository (unit tests)
│       ├── postgres_repository.go   # PostgreSQL adapter via pgx/v5 (zero changes to Service or Handler)
│       ├── service.go               # Business logic with google/uuid & zap (zero HTTP imports)
│       └── handler.go               # Thin Huma v2 typed operations (validation + OpenAPI 3.1 + Scalar)
└── docs/
    ├── LEARNING_PLAN.md             # 6-phase roadmap to master Go web architecture
    └── BEST_PRACTICES.md            # Bad Practice vs Best Practice (Libraries, Safe Migrations, SoC, DRY, GoLand)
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
3. **Automated Guard:** `go test ./...` runs `database.ValidateMigrations(migrations.FS)` and automatically **fails CI/tests** if any `-- +goose Up` migration attempts an unapproved `DROP TABLE` or `DROP COLUMN`.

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

Open the modern **Scalar** interactive OpenAPI 3.1 docs page:
- **Scalar Docs UI:** http://localhost:8080/docs
- **OpenAPI 3.1 Spec:** http://localhost:8080/openapi.json (and `/openapi.yaml`)

### 3. Run unit tests & PostgreSQL integration tests

```bash
# Unit tests + OpenAPI/Scalar tests + Migration Safe-Drop Guard
go test -race -v ./...

# Include real PostgreSQL integration test
TEST_DATABASE_URL="postgres://postgres:postgres@localhost:5432/c3?sslmode=disable" go test -race -v ./...
```

## Further Reading

- [docs/BEST_PRACTICES.md](docs/BEST_PRACTICES.md) — Don't-Reinvent-the-Wheel, Safe Schema Evolution, SoC, Layer Separation, DRY, and GoLand.
- [docs/LEARNING_PLAN.md](docs/LEARNING_PLAN.md) — 6-phase step-by-step plan to master production Go backend engineering.
- [migrations/DEPRECATED.md](migrations/DEPRECATED.md) — Two-phase Deprecate-before-Drop workflow and registry.
