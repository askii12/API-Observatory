package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"time"

	"github.com/askii12/api-observatory/internal/config"
)

func newHTTPServer(handler http.Handler, cfg config.HTTPServer) *http.Server {
	return &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: cfg.ReadHeaderTimeout,
		ReadTimeout:       cfg.ReadTimeout,
		WriteTimeout:      cfg.WriteTimeout,
		IdleTimeout:       cfg.IdleTimeout,
	}
}

// serve runs server on listener until ctx is cancelled, then shuts it down
// gracefully: the listener is closed at once, idle connections are closed,
// and in-flight requests get up to shutdownTimeout to finish. Connections
// still active after that are closed forcibly and an error is returned.
//
// serve returns nil after a clean shutdown and an error if the server fails
// on its own before ctx is cancelled.
func serve(
	ctx context.Context,
	server *http.Server,
	listener net.Listener,
	shutdownTimeout time.Duration,
) error {
	serveErr := make(chan error, 1)

	go func() {
		serveErr <- server.Serve(listener)
	}()

	select {
	case err := <-serveErr:
		return fmt.Errorf("serve HTTP: %w", err)
	case <-ctx.Done():
	}

	log.Printf("Shutting down API, waiting up to %s for in-flight requests", shutdownTimeout)

	// ctx is already cancelled; the shutdown needs its own deadline.
	shutdownCtx, cancel := context.WithTimeout(
		context.WithoutCancel(ctx),
		shutdownTimeout,
	)
	defer cancel()

	if err := server.Shutdown(shutdownCtx); err != nil {
		return errors.Join(
			fmt.Errorf("shutdown HTTP server: %w", err),
			server.Close(),
		)
	}

	// After Shutdown, Serve returns http.ErrServerClosed immediately.
	if err := <-serveErr; !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("serve HTTP: %w", err)
	}

	return nil
}
