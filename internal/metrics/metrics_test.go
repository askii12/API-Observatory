package metrics

import (
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

func TestServerExposesRegistryAndHealth(t *testing.T) {
	registry := NewRegistry()

	counter := prometheus.NewCounter(prometheus.CounterOpts{
		Namespace: Namespace,
		Name:      "test_events_total",
		Help:      "Test events.",
	})
	registry.MustRegister(counter)
	counter.Add(3)

	health := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	})

	server := httptest.NewServer(NewServer(":0", registry, health, false).Handler)
	defer server.Close()

	resp, err := http.Get(server.URL + "/metrics")
	if err != nil {
		t.Fatalf("GET /metrics: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /metrics status = %d, want 200", resp.StatusCode)
	}

	for _, want := range []string{
		"observatory_test_events_total 3",
		"go_goroutines",
	} {
		if !strings.Contains(string(body), want) {
			t.Errorf("/metrics does not contain %q", want)
		}
	}

	resp, err = http.Get(server.URL + "/healthz")
	if err != nil {
		t.Fatalf("GET /healthz: %v", err)
	}
	resp.Body.Close()

	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("GET /healthz status = %d, want the health handler's 503", resp.StatusCode)
	}
}

func TestStartServesUntilStopped(t *testing.T) {
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})

	stop, err := Start("127.0.0.1:0", NewRegistry(), ok, false, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	stop()
}

func TestStartFailsOnBusyPort(t *testing.T) {
	busy := httptest.NewServer(http.NotFoundHandler())
	defer busy.Close()

	addr := busy.Listener.Addr().String()
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})

	if _, err := Start(addr, NewRegistry(), ok, false, slog.New(slog.DiscardHandler)); err == nil {
		t.Fatalf("Start(%s) error = nil, want address in use", addr)
	}
}

func TestNewServerServesPprofOnlyWhenEnabled(t *testing.T) {
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})

	for _, enabled := range []bool{false, true} {
		t.Run(fmt.Sprintf("enabled=%v", enabled), func(t *testing.T) {
			srv := NewServer(":0", NewRegistry(), ok, enabled)
			server := httptest.NewServer(srv.Handler)
			defer server.Close()

			for _, path := range []string{"/debug/pprof/", "/debug/pprof/heap", "/debug/pprof/cmdline"} {
				resp, err := http.Get(server.URL + path)
				if err != nil {
					t.Fatalf("GET %s: %v", path, err)
				}
				resp.Body.Close()

				want := http.StatusNotFound
				if enabled {
					want = http.StatusOK
				}
				if resp.StatusCode != want {
					t.Errorf("GET %s = %d, want %d", path, resp.StatusCode, want)
				}
			}

			// A 30 s CPU profile (pprof's default) must fit the write timeout.
			if enabled && srv.WriteTimeout <= 60*time.Second {
				t.Errorf("WriteTimeout = %v, want more than 60s with pprof", srv.WriteTimeout)
			}
			if !enabled && srv.WriteTimeout != 10*time.Second {
				t.Errorf("WriteTimeout = %v, want 10s without pprof", srv.WriteTimeout)
			}
		})
	}
}
