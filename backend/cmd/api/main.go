// Command api runs the HTTP API (and, with WORKER_EMBEDDED=true, the queue worker).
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
	log := logger.New(cfg.LogLevel, "api")

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	a, err := app.New(ctx, cfg)
	if err != nil {
		return err
	}
	defer a.Close()

	bg := a.RunBackground(ctx)
	workerDone := make(chan struct{})
	go func() {
		defer close(workerDone)
		if cfg.WorkerEmbedded {
			log.Info("embedded worker enabled")
			a.RunWorker(ctx)
		}
	}()

	srv := &http.Server{
		Addr:    cfg.HTTPAddr,
		Handler: a.Router(),
		// Slowloris protection: bound how long a client may take to send headers and body.
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       60 * time.Second,
		WriteTimeout:      60 * time.Second, // SSE handlers lift this per stream
		IdleTimeout:       90 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	errCh := make(chan error, 1)
	go func() {
		log.Info("api listening", "addr", cfg.HTTPAddr, "env", cfg.Env, "ai_provider", cfg.AI.Provider)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
	}
	log.Info("shutting down")
	sctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := srv.Shutdown(sctx); err != nil {
		log.Warn("http shutdown", "error", err.Error())
		_ = srv.Close()
	}
	<-workerDone
	bg.Wait()
	log.Info("bye")
	return nil
}
