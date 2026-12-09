package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/askii12/api-observatory/internal/config"
)

const testWait = 2 * time.Second

// testHTTPConfig has timeouts long enough not to interfere with the tests;
// shutdown timeouts are passed to serve explicitly.
var testHTTPConfig = config.HTTPServer{
	ReadHeaderTimeout: testWait,
	ReadTimeout:       testWait,
	WriteTimeout:      testWait,
	IdleTimeout:       testWait,
}

var testLogger = slog.New(slog.DiscardHandler)

// startServe runs serve on a random local port and returns the base URL and
// a channel that receives serve's result.
func startServe(
	t *testing.T,
	ctx context.Context,
	handler http.Handler,
	shutdownTimeout time.Duration,
) (string, <-chan error) {
	t.Helper()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}

	done := make(chan error, 1)

	go func() {
		done <- serve(ctx, newHTTPServer(handler, testHTTPConfig, testLogger), listener, shutdownTimeout, testLogger)
	}()

	return "http://" + listener.Addr().String(), done
}

func waitServe(t *testing.T, done <-chan error) error {
	t.Helper()

	select {
	case err := <-done:
		return err
	case <-time.After(testWait):
		t.Fatal("serve did not return")
		return nil
	}
}

func TestServeStopsOnContextCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	baseURL, done := startServe(t, ctx, handler, time.Second)

	response, err := http.Get(baseURL)
	if err != nil {
		t.Fatalf("request before shutdown: %v", err)
	}
	response.Body.Close()

	cancel()

	if err := waitServe(t, done); err != nil {
		t.Fatalf("serve() error = %v, want nil", err)
	}

	// The listener is closed: new connections are refused.
	if _, err := http.Get(baseURL); err == nil {
		t.Fatal("request after shutdown succeeded, want connection error")
	}
}

func TestServeWaitsForInFlightRequest(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	started := make(chan struct{})
	release := make(chan struct{})

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-release
		_, _ = io.WriteString(w, "done")
	})

	baseURL, done := startServe(t, ctx, handler, testWait)

	type result struct {
		body string
		err  error
	}
	requestDone := make(chan result, 1)

	go func() {
		response, err := http.Get(baseURL)
		if err != nil {
			requestDone <- result{err: err}
			return
		}
		defer response.Body.Close()

		body, err := io.ReadAll(response.Body)
		requestDone <- result{body: string(body), err: err}
	}()

	<-started
	cancel()

	// While the request is still running, serve must keep waiting.
	select {
	case err := <-done:
		t.Fatalf("serve() returned %v before the in-flight request finished", err)
	case <-time.After(100 * time.Millisecond):
	}

	close(release)

	got := <-requestDone
	if got.err != nil || got.body != "done" {
		t.Fatalf("in-flight request = (%q, %v), want (\"done\", nil)", got.body, got.err)
	}

	if err := waitServe(t, done); err != nil {
		t.Fatalf("serve() error = %v, want nil", err)
	}
}

func TestServeReturnsErrorWhenShutdownTimesOut(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	started := make(chan struct{})
	release := make(chan struct{})
	defer close(release)

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-release
	})

	baseURL, done := startServe(t, ctx, handler, 50*time.Millisecond)

	go func() {
		response, err := http.Get(baseURL)
		if err == nil {
			response.Body.Close()
		}
	}()

	<-started
	cancel()

	err := waitServe(t, done)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("serve() error = %v, want %v", err, context.DeadlineExceeded)
	}
}

func TestServeReturnsErrorWhenServerFails(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	// A closed listener makes Serve fail immediately, without any shutdown.
	listener.Close()

	done := make(chan error, 1)
	go func() {
		done <- serve(
			context.Background(),
			newHTTPServer(http.NotFoundHandler(), testHTTPConfig, testLogger),
			listener,
			time.Second,
			testLogger,
		)
	}()

	err = waitServe(t, done)
	if err == nil {
		t.Fatal("serve() error = nil, want error for a failed listener")
	}
	if errors.Is(err, http.ErrServerClosed) {
		t.Fatalf("serve() error = %v, must not be ErrServerClosed", err)
	}
}
