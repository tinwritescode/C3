# Go Web Codebase Best Practices (Libraries, OpenAPI 3.1, SoC, DRY & GoLand)

This guide compares common **bad practices** against idiomatic **Go best practices**, with direct references to how `C3` solves each problem.

---

## 0. Don't Reinvent the Wheel (Use Modern, Well-Maintained Libraries)

### Bad Practice #0: Building Infrastructure from Scratch or Using Outdated Tools
- Hand-rolling a custom router on raw `net/http`, custom CORS, panic recovery, JSON logging, or env parsing.
- Using legacy **Swagger 2.0 / `swaggo` comment annotations** (`// @Param ... // @Success 200 ...`) that constantly drift out of sync with Go code and render the dated Swagger UI.

### Best Practice: Modern Battle-Tested Go Stack Behind Clean Seams
Use well-maintained libraries for solved problems, wrapped inside thin `internal/platform/` modules so your **domain packages never couple directly to HTTP or framework internals**:

| Concern | Recommended Go Library | Alternatives |
|---|---|---|
| **Web Framework** | `github.com/labstack/echo/v4` | `github.com/gin-gonic/gin`, `github.com/go-chi/chi/v5` |
| **OpenAPI 3.1 + Validation + Docs UI** | `github.com/danielgtaylor/huma/v2` + **Scalar UI** (`/docs`) | `oapi-codegen` (spec-first) + Scalar |
| **Structured Logging** | `go.uber.org/zap` | `github.com/rs/zerolog` |
| **Config / Env** | `github.com/caarlos0/env/v11` + `joho/godotenv` | `github.com/spf13/viper`, `github.com/knadh/koanf` |
| **SQL / Postgres** | `github.com/jackc/pgx/v5` + `sqlc` | `gorm.io/gorm`, `github.com/jmoiron/sqlx` |
| **DB Migrations** | `github.com/pressly/goose/v3` | `github.com/golang-migrate/migrate/v4` |
| **UUID** | `github.com/google/uuid` | `github.com/oklog/ulid/v2` |
| **Testing** | `github.com/stretchr/testify` | `github.com/google/go-cmp` |

---

## 1. Separation of Concerns (SoC) & Layer Separation

### Bad Practice #1: Fat Handlers Mixing HTTP, Business Rules, and SQL
```go
// BAD: One handler parses JSON, checks business rules, runs SQL, and formats errors.
func CreateNote(c echo.Context) error {
    var req Note
    _ = c.Bind(&req)
    if req.Title == "" {
        return c.JSON(400, map[string]string{"err": "bad title"})
    }
    _, err := globalDB.Exec("INSERT INTO notes ...")
    if err != nil {
        return c.JSON(500, map[string]string{"err": err.Error()}) // Leaks SQL details!
    }
    return c.JSON(201, req)
}
```

### Best Practice: Strict Layer Separation Pointing Inward
```text
Echo + Huma Request -> Handler (Transport) -> Service (Domain) -> Repository Interface <- DB Adapter
```

- **Transport (`internal/note/handler.go`)**: Typed Huma input/output structs (`createNoteInput`, `noteOutput`) drive validation AND OpenAPI 3.1 automatically; handlers only invoke `Service` and translate domain errors via `mapDomainError`.
- **Domain (`internal/note/service.go`, `model.go`)**: Pure business rules & sentinel errors. **Zero Echo, Huma, or `net/http` imports.**
- **Persistence (`internal/note/repository.go`)**: Small `Repository` interface defined by the consumer; concrete adapters (in-memory, `pgx`/`sqlc`, GORM) satisfy it without touching business logic.
- **Composition Root (`cmd/api/main.go`)**: Loads config, builds `zap.Logger`, wires Echo + Huma + repositories + services + handlers, runs graceful shutdown. **No global singletons (`var DB`, `var Log`).**

---

### Bad Practice #2: Java-Style Top-Level Layer Folders (`controllers/`, `services/`, `models/`, `utils/`)
Splitting an app into top-level `controllers/`, `services/`, `models/`, `utils/` leads to circular imports, exported internals everywhere, and touching 5 folders for 1 feature change.

### Best Practice: `internal/` + Vertical Feature Slices + `internal/platform/`
- Put shared infrastructure setup in `internal/platform/` (`httpserver`, `logger`).
- Put each business capability in its own vertical slice under `internal/<feature>/` (`internal/note/`).
- Never create grab-bag packages named `utils/`, `helpers/`, or `common/`.

---

## 2. DRY (Don't Repeat Yourself) — The Go Way

| Repeated Boilerplate (Bad Practice) | Idiomatic DRY Solution in `C3` |
|---|---|
| Writing request structs + manual validation checks + separate Swagger comments | Single typed Huma struct (`minLength:"1" maxLength:"120" required:"true" doc:"..."`) generates validation, RFC 9457 errors, OpenAPI 3.1 spec, and Scalar docs (`internal/note/handler.go`) |
| Formatting JSON errors and logging 500s in every `if err != nil` | RFC 9457 Problem Details via Huma + `httpserver.InternalError` & `NewErrorHandler` (`internal/platform/httpserver/error_handler.go`) |
| Copy-pasting CORS, panic recovery, request ID, timeout, body limits | Configured once in `httpserver.New()` via Echo's built-in middlewares (`internal/platform/httpserver/server.go`) |
| Calling `os.Getenv(...)` + `strconv.Atoi(...)` across packages | Parsed once into typed `config.Config` via `caarlos0/env/v11` (`internal/config/config.go`) |

### When NOT to DRY
Keep **Transport Input/Output Structs** (`createNoteInput`), **Domain Entities** (`note.Note`), and **Database Row Structs** separate. Merging them couples your public OpenAPI contract directly to your database schema.

---

## 3. GoLand IDE Best Practices

1. **Enable `golangci-lint` in GoLand** (*Settings → Go → Linters* → point to `.golangci.yml`): catches unhandled errors (`errcheck`), unclosed HTTP bodies (`bodyclose`), context leaks (`contextcheck`), and error wrapping issues (`errorlint`).
2. **Add `-race` to the default Go Test Run Template**: GoLand runs every test with Go's race detector automatically.
3. **Use *Go to Implementation* (`Cmd+Option+B` / `Ctrl+Alt+B`)** on `note.Repository` to navigate seams cleanly.
4. **Use GoLand's built-in HTTP Client / OpenAPI preview** directly against `/openapi.json` alongside the live Scalar UI at `/docs`.
