// Command api is the Composition Root for C3.
//
// Composition Root Rule (SoC): main() ONLY loads typed config, initializes
// shared infrastructure (zap logger, Echo server), wires concrete feature
// slices (Repository -> Service -> Handler), and manages graceful shutdown.
// No business logic or SQL queries belong here.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/tinwritescode/C3/internal/config"
	"github.com/tinwritescode/C3/internal/note"
	"github.com/tinwritescode/C3/internal/platform/httpserver"
	"github.com/tinwritescode/C3/internal/platform/logger"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "c3 exited with error: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	log, err := logger.New(cfg.IsProduction())
	if err != nil {
		return err
	}
	defer func() { _ = log.Sync() }()

	srv := httpserver.New(cfg, log)

	// Wire vertical feature slice: Repository -> Service -> Handler.
	noteRepo := note.NewMemoryRepository()
	noteService := note.NewService(noteRepo, log.Named("note"))
	noteHandler := note.NewHandler(noteService)

	apiV1 := srv.Echo().Group("/api/v1")
	noteHandler.RegisterRoutes(apiV1.Group("/notes"))

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	return srv.Run(ctx)
}
