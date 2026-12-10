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
	"net/http/pprof"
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
//
// With enablePprof, the server also serves net/http/pprof under
// /debug/pprof/ (see registerPprof).
func NewServer(
	addr string,
	gatherer prometheus.Gatherer,
	health http.Handler,
	enablePprof bool,
) *http.Server {
	mux := http.NewServeMux()
	mux.Handle("GET /metrics", promhttp.HandlerFor(gatherer, promhttp.HandlerOpts{}))
	mux.Handle("GET /healthz", health)

	writeTimeout := 10 * time.Second
	if enablePprof {
		registerPprof(mux)
		// pprof refuses a CPU profile or execution trace that would outlast
		// the write timeout, so allow up to a minute.
		writeTimeout = pprofWriteTimeout
	}

	return &http.Server{
		Addr:              addr,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      writeTimeout,
		IdleTimeout:       60 * time.Second,
	}
}

// pprofWriteTimeout lets CPU profiles and execution traces of up to 60
// seconds (?seconds=60) finish; pprof rejects longer ones.
const pprofWriteTimeout = 65 * time.Second

// registerPprof serves the net/http/pprof handlers on mux. They are
// registered explicitly: importing net/http/pprof also registers them on
// http.DefaultServeMux, which this project never serves.
//
// /debug/pprof/ lists the profiles and serves the named ones (heap, allocs,
// goroutine, block, mutex, threadcreate); the block and mutex profiles stay
// empty unless their sampling rate is set, which this project does not do.
func registerPprof(mux *http.ServeMux) {
	mux.HandleFunc("GET /debug/pprof/", pprof.Index)
	mux.HandleFunc("GET /debug/pprof/cmdline", pprof.Cmdline)
	mux.HandleFunc("GET /debug/pprof/profile", pprof.Profile)
	mux.HandleFunc("GET /debug/pprof/symbol", pprof.Symbol)
	mux.HandleFunc("POST /debug/pprof/symbol", pprof.Symbol)
	mux.HandleFunc("GET /debug/pprof/trace", pprof.Trace)
}
