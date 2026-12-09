package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"time"
)

// HTTP server limits. They move to centralized configuration in M3.2.
const (
	readHeaderTimeout = 5 * time.Second
	readTimeout       = 15 * time.Second
	// writeTimeout bounds the whole handler, so it must cover the slowest
	// endpoint: analytics over the maximum 7-day range.
	writeTimeout    = 30 * time.Second
	idleTimeout     = 60 * time.Second
	shutdownTimeout = 15 * time.Second
)

func newHTTPServer(handler http.Handler) *http.Server {
	return &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: readHeaderTimeout,
		ReadTimeout:       readTimeout,
		WriteTimeout:      writeTimeout,
		IdleTimeout:       idleTimeout,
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
