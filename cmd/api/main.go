package main

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/askii12/api-observatory/internal/config"
	"github.com/askii12/api-observatory/internal/storage/postgres"
	httptransport "github.com/askii12/api-observatory/internal/transport/http"
	"github.com/askii12/api-observatory/migrations"
)

const startupTimeout = 10 * time.Second

func main() {
	// log.Fatal skips deferred calls, so it is used only here: run() returns
	// errors and its defers (database pool, signal handling) always execute.
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	cfg, err := config.LoadAPI(os.Getenv)
	if err != nil {
		return err
	}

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

	startupCtx, cancelStartup := context.WithTimeout(ctx, startupTimeout)
	defer cancelStartup()

	db, err := postgres.Open(startupCtx, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("connect to database: %w", err)
	}
	// Deferred before the server starts, so it runs after serve returns:
	// the pool is closed only once in-flight requests have finished.
	defer db.Close()

	log.Println("Database connected")

	if err := migrations.Run(startupCtx, db); err != nil {
		return fmt.Errorf("run database migrations: %w", err)
	}

	log.Println("Database migrations completed")

	// Listening separately from serving reports errors such as a busy port
	// before the API claims to be up.
	listener, err := net.Listen("tcp", cfg.HTTP.Addr)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", cfg.HTTP.Addr, err)
	}

	server := newHTTPServer(newRouter(db), cfg.HTTP)

	log.Printf("API Observatory listening on %s", listener.Addr())

	if err := serve(ctx, server, listener, cfg.HTTP.ShutdownTimeout); err != nil {
		return err
	}

	log.Println("API stopped")
	return nil
}

func newRouter(db *sql.DB) http.Handler {
	// Initialize repositories.
	monitorRepo := postgres.NewMonitorRepository(db)
	probeResultRepo := postgres.NewProbeResultRepository(db)
	analyticsRepo := postgres.NewAnalyticsRepository(db)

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

	mux := http.NewServeMux()

	// Health endpoints.
	mux.HandleFunc("GET /healthz", func(
		w http.ResponseWriter,
		r *http.Request,
	) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"status":"ok"}`))
	})

	mux.HandleFunc("GET /readyz", func(
		w http.ResponseWriter,
		r *http.Request,
	) {
		if err := db.PingContext(r.Context()); err != nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			w.Write([]byte(`{"status":"not_ready"}`))
			return
		}

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"status":"ready"}`))
	})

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

	return mux
}
