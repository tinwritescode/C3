# Go Web Framework & Codebase Best Practices (SoC, Layer Separation, DRY & GoLand)

This guide compares common **bad practices** against idiomatic **Go best practices**, with direct references to how `C3` solves each problem.

---

## 1. Separation of Concerns (SoC) & Layer Separation

### Bad Practice #1: Fat Handlers Mixing HTTP, Business Rules, and Database Queries
```go
// BAD: One function owns JSON parsing, validation, business logic, SQL, and error formatting.
func CreateNote(w http.ResponseWriter, r *http.Request) {
    var req Note
    _ = json.NewDecoder(r.Body).Decode(&req)
    if req.Title == "" {
        http.Error(w, "bad title", 400)
        return
    }
    _, err := globalDB.Exec("INSERT INTO notes ...")
    if err != nil {
        http.Error(w, err.Error(), 500) // Leaks internal SQL error!
        return
    }
    json.NewEncoder(w).Encode(req)
}
```

### Best Practice: Strict Layer Separation with Explicit Dependencies
Split each feature into clear seams where **dependencies point inward toward the domain**:

```text
HTTP Request -> Handler (Transport) -> Service (Domain Rules) -> Repository Interface <- DB Adapter
```

- **Transport (`examples/notes-api/internal/note/handler.go`)**: Parses HTTP input (`c.Bind`), delegates to `Service`, maps domain errors to `c3.HTTPError`, writes HTTP output.
- **Domain (`examples/notes-api/internal/note/service.go`, `model.go`)**: Pure Go structs, business invariants, sentinel errors. **Zero `net/http` or `c3` imports.**
- **Persistence (`examples/notes-api/internal/note/repository.go`)**: Small `Repository` interface defined where it is consumed; concrete adapters (in-memory, Postgres) satisfy it implicitly.
- **Composition Root (`examples/notes-api/cmd/server/main.go`)**: Wires everything together at startup. No global `var DB *sql.DB`.

---

### Bad Practice #2: Java-Style Package-by-Layer Explosion (`controllers/`, `services/`, `models/`, `utils/`)
Splitting an app into top-level `models/`, `services/`, `repositories/`, `controllers/` causes:
- Circular imports between packages
- Exported symbols everywhere (broken encapsulation)
- Scattered feature edits across 5 directories for a single change

### Best Practice: Package by Feature/Responsibility + `internal/`
- Use Go's compiler-enforced `internal/` directory (`internal/router`, `examples/notes-api/internal/note`) to hide implementation details.
- Group cohesive files for one domain slice (`model.go`, `repository.go`, `service.go`, `handler.go`) in one package — or split into subpackages only when the seam genuinely needs independent compilation/ownership.
- Never create grab-bag packages named `utils/`, `helpers/`, or `common/`. Name packages after **what they provide** (`middleware`, `router`, `codec`).

---

### Bad Practice #3: Breaking `net/http` Compatibility
Building a framework with a proprietary server loop that cannot be used as an `http.Handler` breaks `httptest`, reverse proxies, OpenTelemetry wrappers, and standard Go tooling.

### Best Practice: Implement `http.Handler` and Expose Standard `context.Context`
- `c3.App` implements `ServeHTTP(http.ResponseWriter, *http.Request)`.
- `c3.Context` wraps `*http.Request` and exposes `c.Context()` (`context.Context`) so deadlines, cancellations, and trace IDs flow naturally down to services and repositories.

---

## 2. DRY (Don't Repeat Yourself) — The Go Way

Go has a famous proverb: **"A little copying is better than a little dependency."**
Real DRY in Go means **one source of truth for behavior and policy**, NOT premature generic abstractions.

| Repeated Concern (Bad Practice) | Idiomatic DRY Solution in `C3` |
|---|---|
| Writing `json.NewDecoder`, `MaxBytesReader`, unknown-field checks, and 400 error mapping in every handler | Single `Codec` (`codec.go`) + `c.Bind(&req)` + `Validatable` interface |
| Writing `w.WriteHeader(...)` + JSON error struct + `slog.Error(...)` in every `if err != nil` | Handlers return `error` (`HandlerFunc func(*Context) error`) handled in ONE place by `DefaultErrorHandler` (`errors.go`) |
| Copy-pasting auth, logging, panic recovery, CORS, and request IDs into handlers | Composable `Middleware` pipeline (`handler.go`, `middleware/`) |
| Repeating `/api/v1/notes` prefix and auth middleware on every route | `app.Group("/api/v1")` and nested sub-groups (`group.go`) |
| Passing 8 positional constructor arguments or mutating package globals | Functional Options (`options.go`: `c3.New(c3.WithLogger(...))`) |

### When NOT to DRY
- Do **not** merge HTTP request DTOs (`createNoteRequest`) with domain entities (`Note`) or database row structs just to save 5 lines of struct fields. They evolve for different reasons (API contract vs. domain invariants vs. SQL schema).

---

## 3. GoLand IDE & Tooling Best Practices

If you develop your framework in **JetBrains GoLand**, configure these early so the IDE catches bad practices automatically:

1. **Enable `golangci-lint` in GoLand**:
   - Install `golangci-lint` and point GoLand (`Settings -> Go -> Linters`) to this repo's `.golangci.yml`.
   - Catches unchecked errors (`errcheck`), shadowed variables, context leaks (`contextcheck`), unused code, and inefficient allocations.
2. **Use `go test -race ./...` as Default Run Template**:
   - Edit GoLand's *Go Test* run configuration template and add `-race` under *Go tool arguments*. Data races in routers, middleware, and shared stores get caught immediately.
3. **Keep Go Inspections Strict**:
   - Enable GoLand inspections for: *Unhandled error*, *Exported symbol without doc comment*, *Struct tag syntax*, and *Context not passed as first argument*.
4. **Navigate Seams, Not Implementations**:
   - Use GoLand's *Go to Implementation* (`Cmd+Option+B` / `Ctrl+Alt+B`) on interfaces like `c3.Codec` or `note.Repository` to verify your seams stay small and decoupled.
5. **Respect `internal/` Boundaries**:
   - GoLand highlights illegal imports from `internal/` immediately as red errors before you even run `go build`.
