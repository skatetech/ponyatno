// Command worker processes background tasks from the queue.
package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"boilerplate/internal/app"
	"boilerplate/internal/platform/config"
	"boilerplate/internal/platform/logger"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "fatal:", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	// The API owns migrations and seeding; the worker only consumes.
	cfg.AutoMigrate, cfg.SeedDevUsers = false, false
	log := logger.New(cfg.LogLevel, "worker")

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	a, err := app.New(ctx, cfg)
	if err != nil {
		return err
	}
	defer a.Close()
	bg := a.RunBackground(ctx)

	// Small HTTP endpoint for probes and metrics.
	addr := os.Getenv("WORKER_HTTP_ADDR")
	if addr == "" {
		addr = ":8081"
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", a.Health.Live)
	mux.HandleFunc("GET /readyz", a.Health.Ready)
	mux.Handle("GET /metrics", a.Metrics.Handler())
	srv := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() {
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Warn("worker http", "error", err.Error())
		}
	}()

	log.Info("worker started", "concurrency", cfg.WorkerConcurrency, "tasks", a.Registry.Types())
	a.RunWorker(ctx)
	log.Info("shutting down")
	sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = srv.Shutdown(sctx)
	bg.Wait()
	return nil
}
