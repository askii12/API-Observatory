// Package metrics serves Prometheus metrics for the API and the worker.
//
// Each process creates its own registry with NewRegistry and passes it to the
// packages that define metrics (worker, transport). Nothing registers in the
// global default registry, so tests can create isolated registries.
//
// Per ADR-0003, metrics describe the platform itself. Labels never carry
// monitor IDs or URLs: per-monitor history lives in PostgreSQL, and such
// labels would create a time series per monitor.
package metrics

import (
	"net/http"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// Namespace prefixes every metric of this project.
const Namespace = "observatory"

// NewRegistry returns a registry with the Go runtime and process collectors
// (memory, goroutines, GC, CPU, open file descriptors).
func NewRegistry() *prometheus.Registry {
	registry := prometheus.NewRegistry()
	registry.MustRegister(
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
	)
	return registry
}

// NewServer returns an HTTP server for the metrics port: GET /metrics in the
// Prometheus format and GET /healthz answered by health.
//
// Metrics are served on their own address rather than next to the public
// API: they expose internals and belong on an internal network.
func NewServer(addr string, gatherer prometheus.Gatherer, health http.Handler) *http.Server {
	mux := http.NewServeMux()
	mux.Handle("GET /metrics", promhttp.HandlerFor(gatherer, promhttp.HandlerOpts{}))
	mux.Handle("GET /healthz", health)

	return &http.Server{
		Addr:              addr,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
}
