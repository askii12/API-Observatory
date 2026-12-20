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

	"github.com/prometheus/client_golang/prometheus"
	"go.opentelemetry.io/otel"

	"github.com/askii12/api-observatory/internal/config"
	"github.com/askii12/api-observatory/internal/domain"
	"github.com/askii12/api-observatory/internal/logging"
	"github.com/askii12/api-observatory/internal/metrics"
	"github.com/askii12/api-observatory/internal/notify"
	"github.com/askii12/api-observatory/internal/probe"
	"github.com/askii12/api-observatory/internal/storage/postgres"
	"github.com/askii12/api-observatory/internal/summary"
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

	// "api create-key -name <name> -role admin" creates an API key and prints
	// it once; it is how the first admin key is made (ADR-0006).
	if len(os.Args) > 1 && os.Args[1] == "create-key" {
		if err := runCreateKey(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, "create-key failed:", err)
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

	// Nil unless enabled: the endpoint then answers 503 (ADR-0012).
	var summarizer domain.IncidentSummarizer
	if cfg.AISummaries.Enabled {
		summarizer = summary.NewClaude(cfg.AISummaries.Model, registry)
	}

	// Nil when rate limiting is off: it then limits nothing (ADR-0015).
	var rateLimiter *httptransport.RateLimiter
	if cfg.RateLimit != nil {
		rateLimiter = httptransport.NewRateLimiter(*cfg.RateLimit, registry)
	}

	// Trace is outermost, so request logs carry the trace ID; Instrument
	// wraps the router directly to see the matched route.
	handler := httptransport.Trace(
		otel.GetTracerProvider(),
		httptransport.RequestLogger(
			logger,
			httptransport.Instrument(httpMetrics, newRouter(db, summarizer, cfg.Notify, rateLimiter, registry)),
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
		"ai_summaries", cfg.AISummaries.Enabled,
		"rate_limits", cfg.RateLimit != nil,
		"log_level", cfg.Log.Level.String(),
	)

	if err := serve(ctx, server, listener, cfg.HTTP.ShutdownTimeout, logger); err != nil {
		return err
	}

	logger.Info("API stopped")
	return nil
}

func newRouter(
	db *sql.DB,
	summarizer domain.IncidentSummarizer,
	notifyConfig config.Notify,
	limits *httptransport.RateLimiter,
	registerer prometheus.Registerer,
) http.Handler {
	// Initialize repositories.
	monitorRepo := postgres.NewMonitorRepository(db)
	probeResultRepo := postgres.NewProbeResultRepository(db)
	analyticsRepo := postgres.NewAnalyticsRepository(db)
	incidentRepo := postgres.NewIncidentRepository(db)
	channelRepo := postgres.NewNotificationChannelRepository(db)
	apiKeyRepo := postgres.NewAPIKeyRepository(db)
	sloRepo := postgres.NewSLORepository(db)
	maintenanceRepo := postgres.NewMaintenanceRepository(db)
	auditRepo := postgres.NewAuditRepository(db)

	// Initialize handlers.
	// Records configuration changes (ADR-0020).
	auditor := httptransport.NewAuditor(auditRepo, registerer)
	monitorHandler := httptransport.NewMonitorHandler(monitorRepo, auditor)
	probeResultHandler := httptransport.NewProbeResultHandler(
		monitorRepo,
		probeResultRepo,
	)
	analyticsHandler := httptransport.NewAnalyticsHandler(
		monitorRepo,
		analyticsRepo,
	)
	incidentHandler := httptransport.NewIncidentHandler(monitorRepo, incidentRepo, auditor)
	sloHandler := httptransport.NewSLOHandler(monitorRepo, sloRepo)
	locationHandler := httptransport.NewLocationHandler(monitorRepo)
	summaryHandler := httptransport.NewSummaryHandler(incidentRepo, summarizer)
	statusHandler := httptransport.NewStatusHandler(postgres.NewStatusRepository(db))
	channelHandler := httptransport.NewNotificationChannelHandler(
		channelRepo,
		notify.NewChannelTester(
			channelRepo,
			// The same senders, SSRF protection and SMTP server as the notifier.
			notify.NewSender(notify.Config{
				Client:       probe.NewSafeHTTP(nil).Client,
				Timeout:      notify.DefaultTimeout,
				SMTP:         notifyConfig.SMTP,
				DashboardURL: notifyConfig.DashboardURL,
			}),
		),
		auditor,
	)
	maintenanceHandler := httptransport.NewMaintenanceHandler(maintenanceRepo, auditor)
	apiKeyHandler := httptransport.NewAPIKeyHandler(apiKeyRepo, auditor)
	auditHandler := httptransport.NewAuditHandler(auditRepo)
	healthHandler := httptransport.NewHealthHandler(db)
	authn := httptransport.NewAuthenticator(apiKeyRepo, limits)

	mux := http.NewServeMux()

	mux.HandleFunc("GET /healthz", healthHandler.Live)
	// Health endpoints are open: orchestrators call them without credentials.
	mux.HandleFunc("GET /readyz", healthHandler.Ready)
	// The public status page (ADR-0013): open, read-only, cached, limited
	// per client IP (ADR-0015).
	mux.HandleFunc("GET /api/v1/status", limits.Open(statusHandler.Get))

	// Every API route states the role it needs (ADR-0006).
	route := func(pattern string, role domain.Role, handler http.HandlerFunc) {
		mux.Handle(pattern, authn.Require(role, handler))
	}
	viewer, admin := domain.RoleViewer, domain.RoleAdmin

	// Monitor endpoints.
	route("POST /api/v1/monitors", admin, monitorHandler.Create)
	route("GET /api/v1/monitors", viewer, monitorHandler.List)
	route("GET /api/v1/monitors/{id}", viewer, monitorHandler.Get)
	route("PUT /api/v1/monitors/{id}", admin, monitorHandler.Update)
	route("DELETE /api/v1/monitors/{id}", admin, monitorHandler.Delete)
	route("GET /api/v1/monitor-tags", viewer, monitorHandler.ListTags)
	route("GET /api/v1/monitors/{id}/results", viewer, probeResultHandler.List)
	route("GET /api/v1/monitors/{id}/analytics", viewer, analyticsHandler.Get)
	route("GET /api/v1/monitors/{id}/slo", viewer, sloHandler.Get)
	route("GET /api/v1/monitors/{id}/locations", viewer, locationHandler.List)
	route("GET /api/v1/monitors/{id}/incidents", viewer, incidentHandler.ListByMonitor)
	route("GET /api/v1/incidents", viewer, incidentHandler.List)
	route("POST /api/v1/incidents/{id}/acknowledge", admin, incidentHandler.Acknowledge)
	route("POST /api/v1/incidents/{id}/summary", admin, summaryHandler.Create)

	// Maintenance windows (ADR-0016).
	route("GET /api/v1/maintenance-windows", viewer, maintenanceHandler.List)
	route("POST /api/v1/maintenance-windows", admin, maintenanceHandler.Create)
	route("GET /api/v1/maintenance-windows/{id}", viewer, maintenanceHandler.Get)
	route("PUT /api/v1/maintenance-windows/{id}", admin, maintenanceHandler.Update)
	route("DELETE /api/v1/maintenance-windows/{id}", admin, maintenanceHandler.Delete)

	route("GET /api/v1/notification-channels", admin, channelHandler.List)
	route("POST /api/v1/notification-channels", admin, channelHandler.Create)
	route("GET /api/v1/notification-channels/{id}", admin, channelHandler.Get)
	route("PUT /api/v1/notification-channels/{id}", admin, channelHandler.Update)
	route("DELETE /api/v1/notification-channels/{id}", admin, channelHandler.Delete)
	route("POST /api/v1/notification-channels/{id}/test", admin, channelHandler.Test)

	route("GET /api/v1/api-keys", admin, apiKeyHandler.List)
	route("POST /api/v1/api-keys", admin, apiKeyHandler.Create)
	route("DELETE /api/v1/api-keys/{id}", admin, apiKeyHandler.Delete)
	route("GET /api/v1/audit-events", admin, auditHandler.List)

	return mux
}
