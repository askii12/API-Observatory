package metrics

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

const shutdownTimeout = 5 * time.Second

// Start listens on addr and serves /metrics, /healthz and optionally pprof (see NewServer) in
// the background.
//
// Listening happens before Start returns, so a busy port fails the process
// at startup instead of going unnoticed. If serving fails later, the error is
// logged and the process keeps running without metrics. The returned function
// stops the server; call it after the process's main work has stopped, so the
// final state can still be scraped during shutdown.
func Start(
	addr string,
	gatherer prometheus.Gatherer,
	health http.Handler,
	enablePprof bool,
	logger *slog.Logger,
) (stop func(), err error) {
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}

	server := NewServer(addr, gatherer, health, enablePprof)
	server.ErrorLog = slog.NewLogLogger(logger.Handler(), slog.LevelWarn)

	serveDone := make(chan struct{})
	go func() {
		defer close(serveDone)

		if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("metrics server failed", "error", err)
		}
	}()

	return func() {
		ctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()

		if err := server.Shutdown(ctx); err != nil {
			logger.Warn("metrics server shutdown failed", "error", err)
			_ = server.Close()
		}
		<-serveDone
	}, nil
}
