# Go Web Codebase Best Practices (Libraries, SoC, Layer Separation, DRY & GoLand)

This guide compares common **bad practices** against idiomatic **Go best practices**, with direct references to how `C3` solves each problem.

---

## 0. Don't Reinvent the Wheel (Use Well-Maintained Libraries)

### Bad Practice #0: Building Infrastructure from Scratch
Hand-rolling a custom trie router on raw `net/http`, custom CORS headers, custom panic recovery, custom JSON logging, custom env parsing, and manual `if len(req.Title) == 0` checks in every handler leads to:
- Slower delivery and high maintenance burden
- Subtle security and concurrency bugs (CORS edge cases, slowloris, malformed JSON, unescaped logs)
- High onboarding cost for teammates

### Best Practice: Adopt Battle-Tested Go Libraries Behind Clean Seams
Use well-maintained libraries for solved problems, and wrap their setup in thin `internal/platform/` modules so your **domain packages never couple directly to HTTP or framework internals**:

| Concern | Recommended Go Library | Alternatives |
|---|---|---|
| **Web Framework** | `github.com/labstack/echo/v4` | `github.com/gin-gonic/gin`, `github.com/go-chi/chi/v5` |
| **Structured Logging** | `go.uber.org/zap` | `github.com/rs/zerolog` |
| **Validation** | `github.com/go-playground/validator/v10` | `github.com/go-ozzo/ozzo-validation/v4` |
| **Config / Env** | `github.com/caarlos0/env/v11` + `joho/godotenv` | `github.com/spf13/viper`, `github.com/knadh/koanf` |
| **SQL / Postgres** | `github.com/jackc/pgx/v5` + `sqlc` | `gorm.io/gorm`, `github.com/jmoiron/sqlx` |
| **DB Migrations** | `github.com/pressly/goose/v3` | `github.com/golang-migrate/migrate/v4` |
| **UUID** | `github.com/google/uuid` | `github.com/oklog/ulid/v2` |
| **Testing** | `github.com/stretchr/testify` | `github.com/google/go-cmp` |

---

## 1. Separation of Concerns (SoC) & Layer Separation

### Bad Practice #1: Fat Handlers Mixing HTTP, Business Rules, and SQL
```go
// BAD: One Echo handler parses JSON, checks business rules, runs SQL, and formats errors.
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
Echo Request -> Handler (Transport) -> Service (Domain) -> Repository Interface <- DB Adapter
```

- **Transport (`internal/note/handler.go`)**: Calls `httpserver.BindAndValidate[T](c)`, calls `Service`, maps domain errors via `mapDomainError`, returns `c.JSON(...)`.
- **Domain (`internal/note/service.go`, `model.go`)**: Pure business rules & sentinel errors. **Zero Echo or `net/http` imports.**
- **Persistence (`internal/note/repository.go`)**: Small `Repository` interface defined by the consumer; concrete adapters (in-memory, `pgx`/`sqlc`, GORM) satisfy it without touching business logic.
- **Composition Root (`cmd/api/main.go`)**: Loads config, builds `zap.Logger`, wires Echo + repositories + services + handlers, runs graceful shutdown. **No global singletons (`var DB`, `var Log`).**

---

### Bad Practice #2: Java-Style Top-Level Layer Folders (`controllers/`, `services/`, `models/`, `utils/`)
Splitting an app into top-level `controllers/`, `services/`, `models/`, `utils/` leads to circular imports, exported internals everywhere, and touching 5 folders for 1 feature change.

### Best Practice: `internal/` + Vertical Feature Slices + `internal/platform/`
- Put shared infrastructure setup in `internal/platform/` (`httpserver`, `logger`, `validator`).
- Put each business capability in its own vertical slice under `internal/<feature>/` (`internal/note/`).
- Never create grab-bag packages named `utils/`, `helpers/`, or `common/`.

---

## 2. DRY (Don't Repeat Yourself) — The Go Way

| Repeated Boilerplate (Bad Practice) | Idiomatic DRY Solution in `C3` |
|---|---|
| Repeating `c.Bind(&req)` + `c.Validate(&req)` + 400 error checks in every handler | Single generic helper `httpserver.BindAndValidate[T](c)` (`internal/platform/httpserver/bind.go`) |
| Formatting JSON errors and logging 500s in every `if err != nil` | Single centralized Echo `HTTPErrorHandler` (`internal/platform/httpserver/error_handler.go`) |
| Writing manual `if req.Title == ""` checks everywhere | Declarative struct tags via `go-playground/validator/v10` (`validate:"required,min=1,max=120"`) |
| Copy-pasting CORS, panic recovery, request ID, timeout, body limits | Configured once in `httpserver.New()` via Echo's built-in middlewares (`internal/platform/httpserver/server.go`) |
| Calling `os.Getenv(...)` + `strconv.Atoi(...)` across packages | Parsed once into typed `config.Config` via `caarlos0/env/v11` (`internal/config/config.go`) |

### When NOT to DRY
Keep **Transport Request DTOs** (`createNoteRequest` with `validate` tags), **Domain Entities** (`note.Note`), and **Database Row Structs** separate. Merging them couples your public API schema directly to your database columns.

---

## 3. GoLand IDE Best Practices

1. **Enable `golangci-lint` in GoLand** (*Settings → Go → Linters* → point to `.golangci.yml`): catches unhandled errors (`errcheck`), unclosed HTTP bodies (`bodyclose`), context leaks (`contextcheck`), and error wrapping issues (`errorlint`).
2. **Add `-race` to the default Go Test Run Template**: GoLand runs every test with Go's race detector automatically.
3. **Use *Go to Implementation* (`Cmd+Option+B` / `Ctrl+Alt+B`)** on `note.Repository` or `echo.Validator` to navigate seams cleanly.
4. **Enforce `internal/` visibility**: GoLand flags invalid cross-package imports immediately in the editor.
