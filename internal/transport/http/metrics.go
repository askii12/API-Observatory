package httptransport

import (
	"net/http"
	"strconv"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/askii12/api-observatory/internal/metrics"
)

// Metrics holds the HTTP server's Prometheus collectors.
type Metrics struct {
	requests *prometheus.CounterVec
	duration *prometheus.HistogramVec
	inFlight prometheus.Gauge
}

// unmatchedRoute labels requests that matched no route (404, or 405 from
// ServeMux), so arbitrary paths cannot create new time series.
const unmatchedRoute = "unmatched"

// NewMetrics creates the HTTP collectors and registers them with registerer
// (nil: not exported).
func NewMetrics(registerer prometheus.Registerer) *Metrics {
	m := &Metrics{
		requests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: metrics.Namespace,
			Subsystem: "http",
			Name:      "requests_total",
			Help:      "HTTP requests by method, matched route and status code.",
		}, []string{"method", "route", "code"}),
		duration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Namespace: metrics.Namespace,
			Subsystem: "http",
			Name:      "request_duration_seconds",
			Help:      "HTTP request duration by method and matched route.",
			Buckets:   prometheus.DefBuckets,
		}, []string{"method", "route"}),
		inFlight: prometheus.NewGauge(prometheus.GaugeOpts{
			Namespace: metrics.Namespace,
			Subsystem: "http",
			Name:      "requests_in_flight",
			Help:      "HTTP requests being served.",
		}),
	}

	if registerer != nil {
		registerer.MustRegister(m.requests, m.duration, m.inFlight)
	}

	return m
}

// Instrument records request count, duration and in-flight requests, and names
// the request's trace span after the matched route.
//
// It must wrap the ServeMux directly: the route label is the pattern the mux
// matched (r.Pattern, such as "GET /api/v1/monitors/{id}"), which the mux sets
// on the request it receives. Labels are bounded: unknown methods become
// "other" and unmatched paths "unmatched", so clients cannot create series.
func Instrument(m *Metrics, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started := time.Now()

		m.inFlight.Inc()
		defer m.inFlight.Dec()

		recorder := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(recorder, r)

		method := normalizeMethod(r.Method)

		route := r.Pattern
		if route == "" {
			route = unmatchedRoute
		}
		nameSpan(r, route)

		m.requests.WithLabelValues(method, route, strconv.Itoa(recorder.status)).Inc()
		m.duration.WithLabelValues(method, route).Observe(time.Since(started).Seconds())
	})
}

func normalizeMethod(method string) string {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut,
		http.MethodPatch, http.MethodDelete, http.MethodOptions:
		return method
	default:
		return "other"
	}
}
