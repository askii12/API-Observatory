package main

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"go.opentelemetry.io/otel"

	"github.com/askii12/api-observatory/internal/config"
	"github.com/askii12/api-observatory/internal/logging"
	"github.com/askii12/api-observatory/internal/metrics"
	"github.com/askii12/api-observatory/internal/notify"
	"github.com/askii12/api-observatory/internal/probe"
	"github.com/askii12/api-observatory/internal/storage/postgres"
	"github.com/askii12/api-observatory/internal/tracing"
	httptransport "github.com/askii12/api-observatory/internal/transport/http"
	"github.com/askii12/api-observatory/migrations"
)

const startupTimeout = 10 * time.Second

func main() {
	// "api healthcheck" probes a running API and exits 0 or 1; the Docker
	// image uses it as its HEALTHCHECK command.
	if len(os.Args) > 1 && os.Args[1] == "healthcheck" {
		if err := runHealthcheck(); err != nil {
			fmt.Fprintln(os.Stderr, "healthcheck failed:", err)
			os.Exit(1)
		}
		return
	}

	// run returns errors instead of exiting, so its deferred cleanup
	// (database pool, signal handling) always executes before os.Exit.
	if err := run(); err != nil {
		slog.Error("API failed", "error", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.LoadAPI(os.Getenv)
	if err != nil {
		return err
	}

	logger := logging.New(os.Stderr, cfg.Log)
	// Also routes the standard log package and slog's top-level functions
	// through the configured handler.
	slog.SetDefault(logger)

	// Cancelled on SIGINT/SIGTERM. Registered before startup, so a signal
	// during connection or migrations also ends the process cleanly.
	ctx, stop := signal.NotifyContext(
		context.Background(),
		os.Interrupt,
		syscall.SIGTERM,
	)
	defer stop()

	// After the first signal, restore default signal handling: a second
	// Ctrl+C terminates the process immediately instead of waiting.
	go func() {
		<-ctx.Done()
		stop()
	}()

	shutdownTracing, err := tracing.Setup(ctx, cfg.Tracing, "api-observatory-api", logger)
	if err != nil {
		return err
	}
	// Deferred before the database and the server, so it runs after them:
	// spans of the final requests are flushed once the server has drained.
	defer tracing.Flush(shutdownTracing, logger)

	startupCtx, cancelStartup := context.WithTimeout(ctx, startupTimeout)
	defer cancelStartup()

	db, err := postgres.Open(startupCtx, cfg.DatabaseURL, otel.GetTracerProvider())
	if err != nil {
		return fmt.Errorf("connect to database: %w", err)
	}
	// Deferred before the server starts, so it runs after serve returns:
	// the pool is closed only once in-flight requests have finished.
	defer db.Close()

	logger.Info("database connected")

	if err := migrations.Run(startupCtx, db); err != nil {
		return fmt.Errorf("run database migrations: %w", err)
	}

	logger.Info("database migrations completed")

	// Listening separately from serving reports errors such as a busy port
	// before the API claims to be up.
	listener, err := net.Listen("tcp", cfg.HTTP.Addr)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", cfg.HTTP.Addr, err)
	}

	registry := metrics.NewRegistry()
	httpMetrics := httptransport.NewMetrics(registry)

	// Trace is outermost, so request logs carry the trace ID; Instrument
	// wraps the router directly to see the matched route.
	handler := httptransport.Trace(
		otel.GetTracerProvider(),
		httptransport.RequestLogger(
			logger,
			httptransport.Instrument(httpMetrics, newRouter(db)),
		),
	)

	// Deferred after db.Close, so it runs before it: metrics stay available
	// until the API has drained.
	stopMetrics, err := metrics.Start(
		cfg.MetricsAddr,
		registry,
		http.HandlerFunc(httptransport.NewHealthHandler(db).Live),
		cfg.PprofEnabled,
		logger,
	)
	if err != nil {
		_ = listener.Close()
		return fmt.Errorf("start metrics server: %w", err)
	}
	defer stopMetrics()

	server := newHTTPServer(handler, cfg.HTTP, logger)

	logger.Info(
		"API listening",
		"addr", listener.Addr().String(),
		"metrics_addr", cfg.MetricsAddr,
		"tracing", cfg.Tracing.Enabled,
		"pprof", cfg.PprofEnabled,
		"log_level", cfg.Log.Level.String(),
	)

	if err := serve(ctx, server, listener, cfg.HTTP.ShutdownTimeout, logger); err != nil {
		return err
	}

	logger.Info("API stopped")
	return nil
}

func newRouter(db *sql.DB) http.Handler {
	// Initialize repositories.
	monitorRepo := postgres.NewMonitorRepository(db)
	probeResultRepo := postgres.NewProbeResultRepository(db)
	analyticsRepo := postgres.NewAnalyticsRepository(db)
	incidentRepo := postgres.NewIncidentRepository(db)
	channelRepo := postgres.NewNotificationChannelRepository(db)

	// Initialize handlers.
	monitorHandler := httptransport.NewMonitorHandler(monitorRepo)
	probeResultHandler := httptransport.NewProbeResultHandler(
		monitorRepo,
		probeResultRepo,
	)
	analyticsHandler := httptransport.NewAnalyticsHandler(
		monitorRepo,
		analyticsRepo,
	)
	incidentHandler := httptransport.NewIncidentHandler(monitorRepo, incidentRepo)
	channelHandler := httptransport.NewNotificationChannelHandler(
		channelRepo,
		notify.NewChannelTester(
			channelRepo,
			// The same SSRF protection as probes and the notifier.
			notify.NewWebhookSender(probe.NewSafeHTTP(nil).Client, notify.DefaultTimeout),
		),
	)
	healthHandler := httptransport.NewHealthHandler(db)

	mux := http.NewServeMux()

	// Health endpoints.
	mux.HandleFunc("GET /healthz", healthHandler.Live)
	mux.HandleFunc("GET /readyz", healthHandler.Ready)

	// Monitor endpoints.
	mux.HandleFunc("POST /api/v1/monitors", monitorHandler.Create)
	mux.HandleFunc("GET /api/v1/monitors", monitorHandler.List)
	mux.HandleFunc("GET /api/v1/monitors/{id}", monitorHandler.Get)
	mux.HandleFunc("PUT /api/v1/monitors/{id}", monitorHandler.Update)
	mux.HandleFunc("DELETE /api/v1/monitors/{id}", monitorHandler.Delete)
	mux.HandleFunc(
		"GET /api/v1/monitors/{id}/results",
		probeResultHandler.List,
	)
	mux.HandleFunc(
		"GET /api/v1/monitors/{id}/analytics",
		analyticsHandler.Get,
	)
	mux.HandleFunc(
		"GET /api/v1/monitors/{id}/incidents",
		incidentHandler.ListByMonitor,
	)
	mux.HandleFunc("GET /api/v1/incidents", incidentHandler.List)

	mux.HandleFunc("GET /api/v1/notification-channels", channelHandler.List)
	mux.HandleFunc("POST /api/v1/notification-channels", channelHandler.Create)
	mux.HandleFunc("GET /api/v1/notification-channels/{id}", channelHandler.Get)
	mux.HandleFunc("PUT /api/v1/notification-channels/{id}", channelHandler.Update)
	mux.HandleFunc("DELETE /api/v1/notification-channels/{id}", channelHandler.Delete)
	mux.HandleFunc("POST /api/v1/notification-channels/{id}/test", channelHandler.Test)

	return mux
}
