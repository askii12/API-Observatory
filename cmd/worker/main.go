package main

import (
	"context"
	"fmt"
	"log"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/askii12/api-observatory/internal/config"
	"github.com/askii12/api-observatory/internal/probe"
	"github.com/askii12/api-observatory/internal/storage/postgres"
	"github.com/askii12/api-observatory/internal/worker"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	hostname, err := os.Hostname()
	if err != nil {
		return fmt.Errorf("get hostname: %w", err)
	}

	// Unique per process unless WORKER_ID overrides it.
	defaultWorkerID := fmt.Sprintf("%s-%d", hostname, os.Getpid())

	cfg, err := config.LoadWorker(os.Getenv, defaultWorkerID)
	if err != nil {
		return err
	}

	startupCtx, startupCancel := context.WithTimeout(
		context.Background(),
		10*time.Second,
	)

	db, err := postgres.Open(startupCtx, cfg.DatabaseURL)
	startupCancel()

	if err != nil {
		return fmt.Errorf("connect to database: %w", err)
	}
	defer db.Close()

	log.Println("Worker connected to PostgreSQL")

	monitorRepo := postgres.NewMonitorRepository(db)
	resultRepo := postgres.NewProbeResultRepository(db)

	probeEngine := probe.NewHTTPProbe(nil)

	handler, err := worker.NewProbeHandler(
		probeEngine,
		resultRepo,
	)
	if err != nil {
		return fmt.Errorf("create probe handler: %w", err)
	}

	monitorWorker, err := worker.New(
		cfg.Worker,
		monitorRepo,
		handler,
		slog.Default(), // Replaced by a configured logger in M3.3.
	)
	if err != nil {
		return fmt.Errorf("create worker: %w", err)
	}

	ctx, stop := signal.NotifyContext(
		context.Background(),
		os.Interrupt,
		syscall.SIGTERM,
	)
	defer stop()

	// After the first signal, restore default signal handling: a second
	// Ctrl+C terminates the process immediately instead of waiting for
	// in-flight probes.
	go func() {
		<-ctx.Done()
		stop()
	}()

	log.Printf(
		"Worker %s started (poll=%s, concurrency=%d, batch=%d, lease=%s, shutdown_timeout=%s)",
		cfg.Worker.WorkerID,
		cfg.Worker.PollInterval,
		cfg.Worker.Concurrency,
		cfg.Worker.BatchSize,
		cfg.Worker.LeaseDuration,
		cfg.Worker.ShutdownTimeout,
	)

	if err := monitorWorker.Run(ctx); err != nil {
		return fmt.Errorf("worker stopped with error: %w", err)
	}

	log.Println("Worker stopped")
	return nil
}
