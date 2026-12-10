package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/askii12/api-observatory/internal/metrics"
)

const metricsShutdownTimeout = 5 * time.Second

type healthChecker interface {
	CheckHealth(now time.Time) error
}

// healthHandler answers GET /healthz: 200 while the poll loop is making
// progress, 503 with the reason when it is stuck (see Worker.CheckHealth).
func healthHandler(checker healthChecker) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")

		if err := checker.CheckHealth(time.Now()); err != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			_ = json.NewEncoder(w).Encode(map[string]string{
				"status": "unhealthy",
				"error":  err.Error(),
			})
			return
		}

		_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
	})
}

// startMetricsServer listens on addr and serves /metrics and /healthz in the
// background. Listening happens before it returns, so a busy port fails the
// startup instead of being noticed later. The returned function stops the
// server; call it after the worker has stopped, so its final state can still
// be scraped during the drain.
func startMetricsServer(
	addr string,
	gatherer prometheus.Gatherer,
	checker healthChecker,
	logger *slog.Logger,
) (stop func(), err error) {
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}

	server := metrics.NewServer(addr, gatherer, healthHandler(checker))
	server.ErrorLog = slog.NewLogLogger(logger.Handler(), slog.LevelWarn)

	serveDone := make(chan struct{})
	go func() {
		defer close(serveDone)

		// The worker keeps running without metrics; that is worth an error
		// record, not a crash.
		if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("metrics server failed", "error", err)
		}
	}()

	return func() {
		ctx, cancel := context.WithTimeout(context.Background(), metricsShutdownTimeout)
		defer cancel()

		if err := server.Shutdown(ctx); err != nil {
			logger.Warn("metrics server shutdown failed", "error", err)
			_ = server.Close()
		}
		<-serveDone
	}, nil
}
