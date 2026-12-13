package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"go.opentelemetry.io/otel"

	"github.com/askii12/api-observatory/internal/config"
	"github.com/askii12/api-observatory/internal/domain"
	"github.com/askii12/api-observatory/internal/logging"
	"github.com/askii12/api-observatory/internal/metrics"
	"github.com/askii12/api-observatory/internal/notify"
	"github.com/askii12/api-observatory/internal/probe"
	"github.com/askii12/api-observatory/internal/retention"
	"github.com/askii12/api-observatory/internal/storage/postgres"
	"github.com/askii12/api-observatory/internal/tracing"
	"github.com/askii12/api-observatory/internal/worker"
)

func main() {
	// run returns errors instead of exiting, so its deferred cleanup
	// (database pool, signal handling) always executes before os.Exit.
	if err := run(); err != nil {
		slog.Error("worker failed", "error", err)
		os.Exit(1)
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

	logger := logging.New(os.Stderr, cfg.Log)
	// Also routes the standard log package and slog's top-level functions
	// through the configured handler.
	slog.SetDefault(logger)

	shutdownTracing, err := tracing.Setup(context.Background(), cfg.Tracing, "api-observatory-worker", logger)
	if err != nil {
		return err
	}
	// Deferred before the database, so it runs after the worker has stopped:
	// spans of the last probes are flushed.
	defer tracing.Flush(shutdownTracing, logger)

	startupCtx, startupCancel := context.WithTimeout(
		context.Background(),
		10*time.Second,
	)

	db, err := postgres.Open(startupCtx, cfg.DatabaseURL, otel.GetTracerProvider())
	startupCancel()

	if err != nil {
		return fmt.Errorf("connect to database: %w", err)
	}
	defer db.Close()

	logger.Info("database connected")

	scheduler, err := postgres.NewMonitorScheduler(db, cfg.Worker.Location)
	if err != nil {
		return fmt.Errorf("create scheduler: %w", err)
	}
	resultRepo := postgres.NewProbeResultRepository(db)

	registry := metrics.NewRegistry()

	probeEngine := probe.NewHTTPProbe(nil)

	// Webhook and Slack delivery reuse the probe's SSRF protection
	// (ADR-0004, ADR-0014); email goes to the configured SMTP server.
	notifier, err := notify.NewNotifier(
		postgres.NewNotificationOutbox(db),
		notify.NewSender(notify.Config{
			Client:       probeEngine.Client,
			Timeout:      notify.DefaultTimeout,
			SMTP:         cfg.Notify.SMTP,
			DashboardURL: cfg.Notify.DashboardURL,
		}),
		cfg.Worker.WorkerID,
		cfg.Worker.PollInterval,
		logger,
		notify.NewMetrics(registry),
	)
	if err != nil {
		return fmt.Errorf("create notifier: %w", err)
	}

	pruner, err := retention.NewPruner(
		postgres.NewRetentionStore(db),
		cfg.Retention,
		logger,
		retention.NewMetrics(registry),
	)
	if err != nil {
		return fmt.Errorf("create pruner: %w", err)
	}

	workerMetrics := worker.NewMetrics(registry)
	registry.MustRegister(notify.NewStateCollector(
		func(ctx context.Context) (domain.AlertingState, error) { return postgres.AlertingState(ctx, db) },
		logger,
	))

	rules, err := worker.NewRuleEvaluator(postgres.NewRuleStore(db), logger, workerMetrics)
	if err != nil {
		return fmt.Errorf("create rule evaluator: %w", err)
	}

	handler, err := worker.NewProbeHandler(
		probeEngine,
		resultRepo,
		cfg.Worker.Location,
		workerMetrics,
	)
	if err != nil {
		return fmt.Errorf("create probe handler: %w", err)
	}

	monitorWorker, err := worker.New(
		cfg.Worker,
		scheduler,
		handler,
		logger,
		workerMetrics,
	)
	if err != nil {
		return fmt.Errorf("create worker: %w", err)
	}

	stopMetrics, err := metrics.Start(cfg.MetricsAddr, registry, healthHandler(monitorWorker), cfg.PprofEnabled, logger)
	if err != nil {
		return fmt.Errorf("start metrics server: %w", err)
	}
	defer stopMetrics()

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

	logger.Info(
		"worker started",
		"worker_id", cfg.Worker.WorkerID,
		"location", cfg.Worker.Location,
		"poll_interval", cfg.Worker.PollInterval,
		"concurrency", cfg.Worker.Concurrency,
		"batch_size", cfg.Worker.BatchSize,
		"lease_duration", cfg.Worker.LeaseDuration,
		"shutdown_timeout", cfg.Worker.ShutdownTimeout,
		"metrics_addr", cfg.MetricsAddr,
		"tracing", cfg.Tracing.Enabled,
		"pprof", cfg.PprofEnabled,
		"retention_probe_results", cfg.Retention.ProbeResults,
		"retention_notifications", cfg.Retention.Notifications,
		"log_level", cfg.Log.Level.String(),
	)

	// The notifier, the pruner and the rule loop stop with the same
	// signal. In-flight
	// deliveries finish within notify.DefaultTimeout, inside ShutdownTimeout;
	// a DELETE in progress is cancelled and rolled back.
	var background sync.WaitGroup
	background.Go(func() { notifier.Run(ctx) })
	background.Go(func() { rules.Run(ctx) })
	background.Go(func() { pruner.Run(ctx) })

	err = monitorWorker.Run(ctx)
	background.Wait()
	if err != nil {
		return fmt.Errorf("worker stopped with error: %w", err)
	}

	logger.Info("worker stopped", "worker_id", cfg.Worker.WorkerID)
	return nil
}
