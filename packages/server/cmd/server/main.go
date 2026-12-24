package main

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/billstark001/latexmk/packages/server/internal/auth"
	"github.com/billstark001/latexmk/packages/server/internal/compile"
	"github.com/billstark001/latexmk/packages/server/internal/config"
	"github.com/billstark001/latexmk/packages/server/internal/httpapi"
	"github.com/billstark001/latexmk/packages/server/internal/jobs"
	"github.com/billstark001/latexmk/packages/server/internal/metadata"
	"github.com/billstark001/latexmk/packages/server/internal/project"
	"github.com/billstark001/latexmk/packages/server/internal/resources"
	"github.com/billstark001/latexmk/packages/server/internal/sandbox"
	"github.com/billstark001/latexmk/packages/server/internal/store"
)

var (
	version   = "0.6.0"
	commit    = "unknown"
	buildDate = "unknown"
)

func main() {
	if handled, code := runInternal(os.Args[1:], os.Stdin, os.Stdout, os.Stderr); handled {
		os.Exit(code)
	}

	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	cfg, err := config.Load()
	if err != nil {
		logger.Error("configuration error", "error", err)
		os.Exit(2)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := sandbox.Validate(ctx, cfg); err != nil {
		logger.Error("isolated runner initialization failed", "error", err)
		os.Exit(2)
	}
	var db *store.Postgres
	if cfg.DatabaseURL != "" {
		db, err = store.Open(ctx, cfg.DatabaseURL)
		if err != nil {
			logger.Error("database initialization failed", "error", err)
			os.Exit(2)
		}
		defer db.Close()
	}

	meta := metadata.Collect(cfg, metadata.BuildInfo{Version: version, Commit: commit, BuildDate: buildDate})
	if err := metadata.ValidateToolchain(meta, cfg); err != nil {
		logger.Error("toolchain validation failed", "error", err)
		os.Exit(2)
	}
	runner := compile.NewRunner(cfg)
	authManager := auth.New(cfg, db)
	projects, err := project.New(cfg, db)
	if err != nil {
		logger.Error("project storage initialization failed", "error", err)
		os.Exit(2)
	}
	environments, err := resources.New(cfg, meta)
	if err != nil {
		logger.Error("resource environment initialization failed", "error", err)
		os.Exit(2)
	}
	validatedImages := map[string]bool{cfg.RunnerImage: true}
	for _, baseline := range environments.List() {
		if baseline.Image == "" || validatedImages[baseline.Image] {
			continue
		}
		effective := cfg
		effective.RunnerImage = baseline.Image
		probeCtx, probeCancel := context.WithTimeout(context.Background(), 15*time.Second)
		err := sandbox.Validate(probeCtx, effective)
		probeCancel()
		if err != nil {
			logger.Error("registered runner initialization failed", "baseline", baseline.ID, "error", err)
			os.Exit(2)
		}
		validatedImages[baseline.Image] = true
	}
	queue := jobs.New(cfg, meta, runner, projects, db, environments, logger)
	signalCtx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	workerCtx, stopWorkers := context.WithCancel(context.Background())
	defer stopWorkers()
	projects.Start(workerCtx, logger)
	environments.Start(workerCtx)
	queue.Start(workerCtx)
	apiServer := httpapi.New(cfg, meta, runner, authManager, db, projects, queue, environments, logger)
	httpServer := &http.Server{
		Addr:              cfg.Addr,
		BaseContext:       func(net.Listener) context.Context { return workerCtx },
		Handler:           apiServer.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    32 << 10,
	}

	errCh := make(chan error, 1)
	go func() {
		logger.Info(
			"server starting",
			"addr",
			cfg.Addr,
			"version",
			version,
			"profile",
			cfg.ImageProfile,
			"auth_mode",
			cfg.AuthMode,
		)
		errCh <- httpServer.ListenAndServe()
	}()

	select {
	case <-signalCtx.Done():
		logger.Info("shutdown requested")
	case err := <-errCh:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("server stopped unexpectedly", "error", err)
			os.Exit(1)
		}
		return
	}

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer shutdownCancel()
	// Reserve a bounded portion of the total shutdown budget for recording
	// cancellations, interrupting streams and closing workers. SIGTERM must
	// not cancel HTTP requests or stop the scheduler at the start of drain.
	deadline, _ := shutdownCtx.Deadline()
	drainUntil := deadline.Add(-min(2*time.Second, cfg.ShutdownTimeout/5))
	queue.BeginDrain(drainUntil)
	logger.Info("draining accepted work", "deadline", drainUntil)
	timer := time.NewTimer(time.Until(drainUntil))
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-shutdownCtx.Done():
	}
	// Interrupt compiler processes and request contexts at the cutoff even
	// if a database operation is still holding the queue's admission lock.
	// Durable cancellation has its own deadline and survives this signal.
	stopWorkers()
	done := make(chan error, 1)
	go func() {
		cancelErr := queue.CancelRemaining(shutdownCtx)
		done <- errors.Join(cancelErr, httpServer.Shutdown(shutdownCtx), queue.Wait(shutdownCtx))
	}()
	select {
	case err = <-done:
	case <-shutdownCtx.Done():
		err = shutdownCtx.Err()
	}
	if err != nil {
		_ = httpServer.Close()
		logger.Error("server shutdown failed", "error", err)
		os.Exit(1)
	}
	logger.Info("server stopped")
}
