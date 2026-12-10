package httptransport

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
)

func TestInstrumentRecordsRequests(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/monitors/{id}", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})
	mux.HandleFunc("POST /api/v1/monitors", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
	})

	registry := prometheus.NewRegistry()
	metrics := NewMetrics(registry)
	handler := Instrument(metrics, mux)

	for _, req := range []*http.Request{
		httptest.NewRequest(http.MethodGet, "/api/v1/monitors/a", nil),
		httptest.NewRequest(http.MethodGet, "/api/v1/monitors/b", nil),
		httptest.NewRequest(http.MethodPost, "/api/v1/monitors", nil),
		httptest.NewRequest(http.MethodGet, "/no/such/path/123", nil),
		httptest.NewRequest("BREW", "/api/v1/monitors", nil),
	} {
		handler.ServeHTTP(httptest.NewRecorder(), req)
	}

	// Two different IDs share one series; unknown paths and methods
	// collapse into fixed label values.
	expected := `
# HELP observatory_http_requests_total HTTP requests by method, matched route and status code.
# TYPE observatory_http_requests_total counter
observatory_http_requests_total{code="201",method="POST",route="POST /api/v1/monitors"} 1
observatory_http_requests_total{code="404",method="GET",route="GET /api/v1/monitors/{id}"} 2
observatory_http_requests_total{code="404",method="GET",route="unmatched"} 1
observatory_http_requests_total{code="405",method="other",route="unmatched"} 1
`
	if err := testutil.GatherAndCompare(registry, strings.NewReader(expected), "observatory_http_requests_total"); err != nil {
		t.Error(err)
	}

	if got := testutil.CollectAndCount(metrics.duration); got != 4 {
		t.Errorf("duration series = %d, want 4", got)
	}
	if got := testutil.ToFloat64(metrics.inFlight); got != 0 {
		t.Errorf("in-flight requests after serving = %v, want 0", got)
	}
}

func TestInstrumentCountsInFlightRequests(t *testing.T) {
	metrics := NewMetrics(nil)

	var during float64
	handler := Instrument(metrics, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		during = testutil.ToFloat64(metrics.inFlight)
	}))

	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))

	if during != 1 {
		t.Errorf("in-flight requests while serving = %v, want 1", during)
	}
}
