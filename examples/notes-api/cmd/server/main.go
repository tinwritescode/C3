// Command server is the composition root for the example Notes API built on C3.
//
// Composition Root Rule (SoC): main() ONLY reads configuration, wires concrete
// dependencies together, registers routes, and starts the server. No business
// logic or SQL belongs in main.go.
package main

import (
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/tinwritescode/C3"
	"github.com/tinwritescode/C3/examples/notes-api/internal/note"
	"github.com/tinwritescode/C3/middleware"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
		Level: slog.LevelInfo,
	}))

	addr := os.Getenv("ADDR")
	if addr == "" {
		addr = ":8080"
	}

	// 1. Initialize C3 with explicit options (no global state).
	app := c3.New(
		c3.WithLogger(logger),
		c3.WithServerTimeouts(5*time.Second, 15*time.Second, 60*time.Second),
		c3.WithShutdownTimeout(10*time.Second),
	)

	// 2. Register cross-cutting concerns once via middleware (DRY).
	app.Use(
		middleware.RequestID(),
		middleware.Logger(),
		middleware.Recover(),
		middleware.Timeout(10*time.Second),
		middleware.CORS(middleware.DefaultCORSConfig()),
	)

	// 3. Health endpoint.
	app.GET("/healthz", func(c *c3.Context) error {
		return c.JSON(http.StatusOK, map[string]string{"status": "ok"})
	})

	// 4. Wire layered feature slice: Repository -> Service -> Handler.
	noteRepo := note.NewMemoryRepository()
	noteService := note.NewService(noteRepo)
	noteHandler := note.NewHandler(noteService)

	apiV1 := app.Group("/api/v1")
	noteHandler.RegisterRoutes(apiV1.Group("/notes"))

	// 5. Run with graceful shutdown on SIGINT / SIGTERM.
	if err := app.ListenAndServe(addr); err != nil {
		logger.Error("server exited with error", slog.Any("error", err))
		os.Exit(1)
	}
}
