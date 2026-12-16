<div align="center">

# C3 — Production-Grade Go Web Architecture

**Clean, idiomatic Go backend architecture built on battle-tested libraries, IETF HTTP standards, strict layer separation, type-safe SQL, and zero-downtime migrations.**

[![CI](https://github.com/tinwritescode/C3/actions/workflows/ci.yml/badge.svg)](https://github.com/tinwritescode/C3/actions/workflows/ci.yml)
[![Go Version](https://img.shields.io/badge/Go-1.26+-00ADD8?logo=go&logoColor=white)](https://go.dev/)
[![OpenAPI 3.1](https://img.shields.io/badge/OpenAPI-3.1.0-6BA539?logo=openapiinitiative&logoColor=white)](https://c3-api.tinwritescode.xyz/openapi.json)
[![PostgreSQL](https://img.shields.io/badge/PostgreSQL-16+-4169E1?logo=postgresql&logoColor=white)](https://www.postgresql.org/)
[![Deployed on Railway](https://img.shields.io/badge/Railway-Serverless-0B0D0E?logo=railway&logoColor=white)](https://c3.tinwritescode.xyz)

[**Interactive Docs & Guides**](https://c3.tinwritescode.xyz) · [**Live API Reference (Scalar)**](https://c3-api.tinwritescode.xyz/docs) · [**OpenAPI 3.1 Spec**](https://c3-api.tinwritescode.xyz/openapi.json)

</div>

---

## Overview

**C3** is a reference Go web service and interactive engineering handbook designed around three core principles:

1. **Don't Reinvent the Wheel** — Compose widely used, actively maintained Go libraries (`echo/v4`, `huma/v2`, `pgx/v5`, `sqlc`, `goose/v3`, `zap`, `golang-jwt/jwt/v5`) behind narrow, testable seams instead of hand-rolling infrastructure.
2. **Strict Separation of Concerns (SoC) & DRY** — Organize features as vertical slices (`internal/note/`) where domain models and business services have **zero HTTP, JWT, or SQL driver imports**, wired once in a thin Composition Root (`cmd/api/main.go`).
3. **Production Reliability & IETF Standards** — Ship the mechanisms real production APIs require: `Idempotency-Key` deduplication, `ETag`/`If-Match` optimistic locking, keyset cursor pagination, tiered rate limiting, advisory-locked startup migrations, and an automated CI guard against unsafe schema drops.

---

## Architecture

```mermaid
flowchart LR
    Client["Client / Scalar UI"] --> Echo["Echo v4 Middleware<br/>RequestID · Zap Log · Recover<br/>CORS · BodyLimit · RateLimit"]
    Echo --> Auth["echo-jwt/v4<br/>Bearer JWT + OpenAPI Security"]
    Auth --> Idem["Idempotency-Key Middleware<br/>PostgreSQL ON CONFLICT Lock"]
    Idem --> Handler["Huma v2 Handler<br/>Validation · OpenAPI 3.1 · RFC 9457"]
    Handler --> Service["Domain Service<br/>Pure Go · Zero HTTP/SQL Imports"]
    Service --> Repo["Repository Interface<br/>(Consumer-Owned Seam)"]
    Repo --> PgRepo["PostgresRepository<br/>sqlc + pgx/v5"]
    Repo -.-> MemRepo["MemoryRepository<br/>(Unit Tests)"]
    PgRepo --> PG[("PostgreSQL 16+<br/>goose/v3 Advisory-Locked Migrations")]
```

### Live Two-Service Serverless Deployment

| Service | Runtime | Live URL | Highlights |
|---|---|---|---|
| **API Backend (`c3-api`)** | ~15 MB Distroless Go binary | [c3-api.tinwritescode.xyz/docs](https://c3-api.tinwritescode.xyz/docs) | Echo v4 + Huma v2 + Scalar UI, `DB_MIN_CONNS=0` + `sleepApplication: true` |
| **Docs Frontend (`c3-docs`)** | Astro Starlight + Caddy (~5 MB RAM) | [c3.tinwritescode.xyz](https://c3.tinwritescode.xyz) | 6-phase learning roadmap, engineering guides, Pagefind search, View Transitions |
| **Database (`Postgres`)** | Railway Managed PostgreSQL | Private Internal Network | Embedded `goose/v3` auto-migrations on startup, zero public egress |

---

## IETF RFC & Open Standards Compliance

Every API convention in C3 maps directly to an official specification rather than ad-hoc custom formats:

| Capability | Standard / Specification | Implementation in C3 |
|---|---|---|
| **Error Responses** | **RFC 9457** (`application/problem+json`) | Huma v2 + centralized `httpserver.NewErrorHandler` (masks internal `500` causes) |
| **API Schema & Docs** | **OpenAPI 3.1.0** | Go struct tags drive validation, schema & **Scalar UI** at `/docs` (zero Swagger comments) |
| **Authentication** | **RFC 7519** (JWT) + **RFC 6750** (`Bearer`) + **OIDC Core 1.0** + **RFC 7636** (PKCE `S256`) + **RFC 9700** | `golang-jwt/jwt/v5`, `echo-jwt/v4`, `coreos/go-oidc/v3`, `golang.org/x/oauth2`, Passwordless OTP/Magic Link, rotating refresh tokens |
| **Idempotency** | **`draft-ietf-httpapi-idempotency-key-header`** + **RFC 9651** | PostgreSQL-backed `Idempotency-Key` (`409` in-flight, `422` payload mismatch, `Idempotency-Replayed: true`) |
| **Optimistic Concurrency** | **RFC 9110** (`ETag` + `If-Match` → `412`) + **RFC 6585** (`428`) | Strong `ETag` on `GET`/`POST`/`PATCH` (`Location` on `201`), partial `COALESCE` + owner-scoped `ANY` / `*` `sqlc` update |
| **Pagination** | **Google AIP-158** / Stripe Keyset + **RFC 8288** (`Link`) | Generic `CursorPage[T]` with `O(1)` `(owner_id, created_at, id)` index seek + `Link: <...>; rel="next"` |
| **Rate Limiting** | **RFC 6585 §4** (`429`) + **RFC 9110 §10.2.3** (`Retry-After`) | IP-scoped Echo `RateLimiter` (4× NAT ceiling, stricter on `/api/v1/auth/*` mutations/OIDC, proxy-aware via `TRUST_PROXY_HEADERS`) + post-auth verified JWT `PrincipalRateLimiter` |
| **Schema Evolution** | Expand–Contract (**Deprecate-before-Drop**) | `goose/v3` Postgres session advisory lock + automated `migration_guard.go` CI test |

---

## Technology Stack

| Layer | Library / Tool | Responsibility |
|---|---|---|
| **HTTP & Middleware** | [`labstack/echo/v4`](https://github.com/labstack/echo) | Routing, RequestID, Recover, CORS, BodyLimit, ContextTimeout, RateLimiter |
| **OpenAPI & Validation** | [`danielgtaylor/huma/v2`](https://huma.rocks) + [**Scalar**](https://scalar.com) | Typed operations, JSON Schema validation, RFC 9457 errors, OpenAPI 3.1 + Scalar UI |
| **Auth & OIDC** | [`coreos/go-oidc/v3`](https://github.com/coreos/go-oidc) + [`golang.org/x/oauth2`](https://pkg.go.dev/golang.org/x/oauth2) + [`echo-jwt/v4`](https://github.com/labstack/echo-jwt) + [`jwt/v5`](https://github.com/golang-jwt/jwt) | Google & generic OIDC (PKCE S256), Passwordless OTP/Magic Link, RFC 9700 Refresh Token rotation, HS256 JWT |
| **PostgreSQL & SQL** | [`jackc/pgx/v5`](https://github.com/jackc/pgx) + [`sqlc`](https://sqlc.dev) | Connection pooling + compile-time type-safe Go generated directly from `migrations/` & SQL |
| **Migrations** | [`pressly/goose/v3`](https://github.com/pressly/goose) | `embed.FS` startup auto-migrations with `PostgresSessionLocker` advisory locks |
| **Logging & Config** | [`go.uber.org/zap`](https://github.com/uber-go/zap), [`caarlos0/env/v11`](https://github.com/caarlos0/env) | Structured JSON/console logging; typed env config with production `JWT_SECRET` guard |
| **Testing & Linting** | [`stretchr/testify`](https://github.com/stretchr/testify), [`golangci-lint` v2](https://golangci-lint.run/) | Race-detected unit & real Postgres integration tests, static analysis & `sqlc diff` in CI |
| **Docs Frontend** | [**Astro Starlight**](https://starlight.astro.build/) + [`starlight-theme-vintage`](https://github.com/HiDeoo/starlight-theme-vintage) | Interactive learning phases, Pagefind full-text search, Speculation Rules prerendering |

---

## Project Layout

```text
C3/
├── .github/workflows/ci.yml           # CI: gofmt, go vet, golangci-lint v2, sqlc diff, Safe-Drop guard, Postgres -race tests, docs build
├── Dockerfile                         # Minimal ~15 MB distroless Go API container (c3-api)
├── docker-compose.yml                 # Local PostgreSQL 16 (+ optional Adminer via --profile tools)
├── sqlc.yaml                          # Compiles migrations/ + SQL queries -> notesql/, idemsql/ & identitysql/
├── migrations/
│   ├── embed.go                       # //go:embed *.sql into the Go binary
│   ├── 00001_create_notes.sql         # Initial notes table + composite (created_at, id) keyset index
│   ├── 00002_add_notes_version_and_idempotency.sql
│   ├── 00003_add_notes_owner_and_idempotency_headers.sql
│   ├── 00004_add_users_oidc_passwordless_refresh.sql
│   └── DEPRECATED.md                  # Two-phase Deprecate-before-Drop registry & policy
├── cmd/api/main.go                    # Composition Root ONLY (zero business logic or SQL)
├── internal/
│   ├── config/                        # Typed env config + Railway PORT support + prod JWT_SECRET guard
│   ├── platform/
│   │   ├── auth/                      # TokenManager + echo-jwt/v4 + RequireBearerAuth (DRY middleware + OpenAPI)
│   │   ├── database/                  # pgxpool + goose/v3 advisory-locked migrator + Safe-Drop CI guard
│   │   ├── httpserver/                # Echo v4 + Huma v2 (Scalar) + Zap logger + RateLimiter + RFC 9457 errors
│   │   ├── idempotency/               # Idempotency-Key middleware + PostgresStore (sqlc) + MemoryStore
│   │   ├── logger/                    # Uber Zap structured logger factory (dev/prod)
│   │   ├── mailer/                    # Pluggable Sender seam (LogSender, ResendSender, SMTPSender)
│   │   └── pagination/                # Reusable generic CursorPage[T] & OffsetPage[T] + opaque base64url cursor
│   ├── identity/                      # Vertical Feature Slice: Passwordless OTP/Magic Link, Google/OIDC PKCE, Refresh Rotation
│   │   ├── sql/queries.sql            # Users, OIDC states, hashed challenges & transactional refresh rotation
│   │   ├── identitysql/               # sqlc-generated type-safe pgx/v5 code (DO NOT EDIT)
│   │   ├── oidc.go                    # OIDCProvider seam + CoreOSOIDCProvider (coreos/go-oidc/v3 + PKCE S256)
│   │   ├── model.go / service.go      # Pure domain logic (zero HTTP/SQL/JWT imports)
│   │   └── handler.go                 # Thin Huma v2 transport (/api/v1/auth/passwordless/*, /oidc/*, /refresh, /logout, /profile)
│   └── note/                          # Vertical Feature Slice (strict inward layer separation)
│       ├── sql/queries.sql            # Keyset pagination + optimistic-locked UPDATE queries
│       ├── notesql/                   # sqlc-generated type-safe pgx/v5 code (DO NOT EDIT)
│       ├── model.go                   # Pure domain entities & sentinel errors (zero HTTP/DB imports)
│       ├── repository.go              # Consumer-owned Repository interface + MemoryRepository
│       ├── postgres_repository.go     # Thin PostgreSQL adapter wrapping notesql.Queries
│       ├── service.go                 # Business rules & pagination orchestration (zero HTTP/SQL imports)
│       └── handler.go                 # Thin Huma v2 transport (ETag/If-Match, Link header, OpenAPI 3.1)
└── web/                               # Independent Astro Starlight interactive docs app (c3-docs)
    ├── Dockerfile                     # Multi-stage Node 24 -> Caddy 2 static container
    ├── Caddyfile                      # zstd/gzip + immutable & stale-while-revalidate Cache-Control
    └── src/content/docs/              # 6 Learning Phases + Engineering Guides (API Standards, Reliability, Migrations)
```

---

## Safe Schema Removal (Zero-Downtime Migrations)

C3 enforces a **two-phase Expand–Contract (Deprecate-before-Drop)** workflow so rolling deployments and rollbacks never fail with missing-table or missing-column errors:

1. **Release N (Deprecate, don't drop):** Remove Go code referencing the table/column, keep the DB schema intact, annotate it with `COMMENT ON TABLE/COLUMN`, and record it in [`migrations/DEPRECATED.md`](migrations/DEPRECATED.md).
2. **Release N+1 (Drop safely):** Once all environments run Release N cleanly, add a cleanup migration with an explicit header referencing the earlier deprecation version:
   ```sql
   -- +goose Up
   -- safe-drop: deprecated-in=00002 confirmed-unused-in-all-envs
   ALTER TABLE notes DROP COLUMN IF EXISTS legacy_field;
   ```
3. **Automated CI Gate:** `internal/platform/database/migration_guard.go` runs inside `go test ./...` and `.github/workflows/ci.yml`, automatically failing any PR that introduces an unapproved `DROP TABLE` or `DROP COLUMN` under `-- +goose Up`.

---

## Quick Start

### 1. Run Locally (API + PostgreSQL + Interactive Docs)

```bash
cp .env.example .env
make up            # Starts PostgreSQL 16 (or `make db-tools` to also start Adminer on :8081)
make run           # Connects pgxpool, runs embedded migrations, serves API + Scalar at http://localhost:8080/docs
```

Launch the interactive **Astro Starlight** learning docs locally:

```bash
pnpm --dir web install
make docs          # Serves interactive docs at http://localhost:4321
```

### 2. Try the Live API in 30 Seconds

You can explore interactively at [**c3-api.tinwritescode.xyz/docs**](https://c3-api.tinwritescode.xyz/docs) or via `curl`:

```bash
BASE="https://c3-api.tinwritescode.xyz"

# 1. Authenticate (JWT Bearer token)
TOKEN=$(curl -fsS -X POST "$BASE/api/v1/auth/token" \
  -H "Content-Type: application/json" \
  -d '{"username":"demo","password":"demo1234"}' | jq -r .access_token)

# 2. Idempotent POST (retry with the same key replays the exact response & sets Idempotency-Replayed: true)
curl -i -X POST "$BASE/api/v1/notes" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -H "Idempotency-Key: 9b1deb4d-3b7d-4bad-9bdd-2b0d7b3dcb6d" \
  -d '{"title":"Master Go SoC","body":"Clean seams over framework lock-in."}'

# 3. Optimistic Concurrency Update (RFC 9110 If-Match -> 200 + ETag: "2"; stale ETag -> 412 Precondition Failed)
curl -i -X PATCH "$BASE/api/v1/notes/<NOTE_ID>" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -H 'If-Match: "1"' \
  -d '{"title":"Master Go SoC (v2)","body":"Updated safely with If-Match."}'

# 4. Cursor Pagination (RFC 8288 Link header + opaque next_cursor)
curl -i "$BASE/api/v1/notes?limit=10" \
  -H "Authorization: Bearer $TOKEN"
```

---

## Quality Gates & CI

Run the exact same checks that execute on every pull request in [`.github/workflows/ci.yml`](.github/workflows/ci.yml):

```bash
make ci            # Runs gofmt check, go vet, golangci-lint v2, sqlc vet/diff, go test -race, and Starlight docs build

# Include real PostgreSQL integration tests (migrations + sqlc CRUD + idempotency + optimistic locking)
TEST_DATABASE_URL="postgres://postgres:postgres@localhost:5432/c3?sslmode=disable" go test -race -cover -v ./...
```

---

## Documentation & Engineering Guides

All architectural phases and contributor playbooks live in the interactive docs site at [**c3.tinwritescode.xyz**](https://c3.tinwritescode.xyz):

- **Learning Roadmap (Phases 1–6):** Layout & Config → Echo Middleware & Shutdown → OpenAPI 3.1, Scalar & JWT → Vertical Slices & `sqlc` → Safe Auto-Migrations → Testing, Linting & CI.
- **Engineering Guides:**
  - [OIDC (Google) & Passwordless Auth Tutorial](https://c3.tinwritescode.xyz/guides/oidc-and-passwordless-auth/) *(Google OIDC PKCE S256, Email OTP + Magic Link, Refresh Rotation)*
  - [Adding a New API / Feature Service](https://c3.tinwritescode.xyz/guides/adding-a-new-service/) *(mandatory design gate & PR checklist)*
  - [API Reliability & Production Edge Cases](https://c3.tinwritescode.xyz/guides/api-reliability-patterns/) *(10 production scenarios + RFC matrix)*
  - [API Response & Pagination Standards](https://c3.tinwritescode.xyz/guides/api-response-standards/) *(Cursor vs. Offset & RFC 9457)*
  - [Best Practices & GoLand Setup](https://c3.tinwritescode.xyz/guides/best-practices/)
  - [Safe Schema Migrations](https://c3.tinwritescode.xyz/guides/safe-migrations/)
