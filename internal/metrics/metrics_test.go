package metrics

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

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

	server := httptest.NewServer(NewServer(":0", registry, health).Handler)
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

	stop, err := Start("127.0.0.1:0", NewRegistry(), ok, slog.New(slog.DiscardHandler))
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

	if _, err := Start(addr, NewRegistry(), ok, slog.New(slog.DiscardHandler)); err == nil {
		t.Fatalf("Start(%s) error = nil, want address in use", addr)
	}
}
