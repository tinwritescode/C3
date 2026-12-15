package c3

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os/signal"
	"syscall"
)

// NewServer constructs an *http.Server configured with App's timeouts and handler.
func (a *App) NewServer(addr string) *http.Server {
	return &http.Server{
		Addr:         addr,
		Handler:      a,
		ReadTimeout:  a.readTimeout,
		WriteTimeout: a.writeTimeout,
		IdleTimeout:  a.idleTimeout,
	}
}

// Run starts the HTTP server on addr and shuts it down gracefully when ctx is canceled.
// Accepting a context makes server lifecycle deterministic and directly testable.
func (a *App) Run(ctx context.Context, addr string) error {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	return a.Serve(ctx, ln)
}

// Serve runs the HTTP server on an existing net.Listener with graceful shutdown.
// Separating Listen from Serve allows tests to bind ephemeral ":0" ports cleanly.
func (a *App) Serve(ctx context.Context, ln net.Listener) error {
	srv := a.NewServer(ln.Addr().String())
	errCh := make(chan error, 1)

	go func() {
		a.logger.Info("c3 server listening", slog.String("addr", ln.Addr().String()))
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
			return
		}
		errCh <- nil
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		a.logger.Info("c3 server shutting down")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), a.shutdownTimeout)
		defer cancel()

		if err := srv.Shutdown(shutdownCtx); err != nil {
			return err
		}
		return <-errCh
	}
}

// ListenAndServe runs the server until SIGINT or SIGTERM is received.
func (a *App) ListenAndServe(addr string) error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	return a.Run(ctx, addr)
}
