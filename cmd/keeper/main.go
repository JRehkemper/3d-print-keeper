// Command keeper is the 3D Print Keeper application: an HTTP server that
// archives 3D-printing files. The migrate, import, and backup subcommands
// are stubs until their issues land (002, 005, 018).
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/jrehkemper/3d-print-keeper/internal/config"
	"github.com/jrehkemper/3d-print-keeper/internal/web"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := run(ctx, os.Args[1:]); err != nil {
		slog.Error("keeper: fatal", "error", err)
		os.Exit(1)
	}
}

// run dispatches the subcommand. It returns a non-nil error for a missing
// subcommand, an unknown one, or a not-yet-implemented one.
func run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("keeper: missing subcommand (try: keeper serve|migrate|import|backup)")
	}
	switch args[0] {
	case "serve":
		return serve(ctx)
	case "migrate", "import", "backup":
		return fmt.Errorf("keeper %s: not implemented yet", args[0])
	default:
		return fmt.Errorf("keeper: unknown subcommand %q", args[0])
	}
}

// serve loads the configuration, starts the HTTP server, and shuts it down
// gracefully when ctx is cancelled (SIGINT/SIGTERM): it stops accepting
// connections and lets in-flight requests finish within a bounded window.
func serve(ctx context.Context) error {
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("keeper serve: %w", err)
	}

	srv := &http.Server{
		Addr:    cfg.ListenAddr,
		Handler: web.Handler(web.StaticFS()),
		// ReadHeaderTimeout guards against slow-header clients; everything
		// else stays on net/http defaults.
		ReadHeaderTimeout: 10 * time.Second,
	}

	// The server runs in a goroutine; it stops when Shutdown completes
	// (ErrServerClosed) or on a fatal listen error. The error channel is
	// buffered so the goroutine never blocks.
	errCh := make(chan error, 1)
	go func() {
		slog.Info("keeper serve: listening", "addr", cfg.ListenAddr)
		if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
			errCh <- fmt.Errorf("keeper serve: listen and serve: %w", err)
		}
	}()

	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		slog.Info("keeper: shutting down")
		return srv.Shutdown(shutdownCtx)
	case err := <-errCh:
		return err
	}
}
