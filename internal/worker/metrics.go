package worker

import (
	"github.com/prometheus/client_golang/prometheus"

	"github.com/askii12/api-observatory/internal/domain"
	"github.com/askii12/api-observatory/internal/metrics"
)

// Metrics holds the worker's Prometheus collectors. Labels never identify a
// monitor (ADR-0003); per-monitor results are stored in PostgreSQL.
type Metrics struct {
	claimed           prometheus.Counter
	claimErrors       prometheus.Counter
	failures          *prometheus.CounterVec
	discarded         prometheus.Counter
	inFlight          prometheus.Gauge
	lastPoll          prometheus.Gauge
	probes            *prometheus.CounterVec
	probeDuration     prometheus.Histogram
	incidents         *prometheus.CounterVec
	ruleRuns          *prometheus.CounterVec
	ruleDuration      prometheus.Histogram
	baselineRefreshes *prometheus.CounterVec
	baselineDuration  prometheus.Histogram
	dailyRefreshes    *prometheus.CounterVec
	suppressed        *prometheus.CounterVec
	reminders         prometheus.Counter
	info              *prometheus.GaugeVec
}

// Results for observatory_worker_rule_runs_total.
const (
	ruleRunCompleted = "completed"
	ruleRunSkipped   = "skipped"
	ruleRunError     = "error"
)

// Reasons for observatory_worker_monitor_failures_total.
const (
	failureLeaseLost = "lease_lost"
	failureError     = "error"
)

// NewMetrics creates the worker's collectors and registers them with
// registerer. With a nil registerer they work but are not exported, which is
// what tests and callers without a metrics endpoint need.
func NewMetrics(registerer prometheus.Registerer) *Metrics {
	const subsystem = "worker"

	m := &Metrics{
		info: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Namespace: metrics.Namespace,
			Subsystem: subsystem,
			Name:      "info",
			Help:      "Always 1; its label is the location this worker checks from (ADR-0011).",
		}, []string{"location"}),
		claimed: prometheus.NewCounter(prometheus.CounterOpts{
			Namespace: metrics.Namespace,
			Subsystem: subsystem,
			Name:      "monitors_claimed_total",
			Help:      "Monitors claimed for probing.",
		}),
		claimErrors: prometheus.NewCounter(prometheus.CounterOpts{
			Namespace: metrics.Namespace,
			Subsystem: subsystem,
			Name:      "claim_errors_total",
			Help:      "Failed attempts to claim due monitors, for example because PostgreSQL was unavailable.",
		}),
		failures: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: metrics.Namespace,
			Subsystem: subsystem,
			Name:      "monitor_failures_total",
			Help:      "Monitors whose processing failed: lease_lost (lease expired or taken over) or error.",
		}, []string{"reason"}),
		discarded: prometheus.NewCounter(prometheus.CounterOpts{
			Namespace: metrics.Namespace,
			Subsystem: subsystem,
			Name:      "results_discarded_total",
			Help:      "Probe results discarded because the monitor was deleted during the probe.",
		}),
		inFlight: prometheus.NewGauge(prometheus.GaugeOpts{
			Namespace: metrics.Namespace,
			Subsystem: subsystem,
			Name:      "monitors_in_flight",
			Help:      "Monitors being probed or having their results saved; at most the configured concurrency.",
		}),
		lastPoll: prometheus.NewGauge(prometheus.GaugeOpts{
			Namespace: metrics.Namespace,
			Subsystem: subsystem,
			Name:      "last_poll_timestamp_seconds",
			Help:      "Unix time when the poll loop last completed a poll, successful or not.",
		}),
		probes: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: metrics.Namespace,
			Subsystem: subsystem,
			Name:      "probes_total",
			Help:      "Completed probes by result: success or failure of the monitored endpoint.",
		}, []string{"result"}),
		probeDuration: prometheus.NewHistogram(prometheus.HistogramOpts{
			Namespace: metrics.Namespace,
			Subsystem: subsystem,
			Name:      "probe_duration_seconds",
			Help:      "Duration of probes, including DNS resolution; bounded by the monitor timeout (at most 30s).",
			Buckets:   []float64{0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 20, 30},
		}),
		reminders: prometheus.NewCounter(prometheus.CounterOpts{
			Namespace: metrics.Namespace,
			Subsystem: subsystem,
			Name:      "incident_reminders_total",
			Help:      "Reminders queued for open, unacknowledged down incidents (ADR-0023), one per incident whatever the number of channels.",
		}),
		incidents: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: metrics.Namespace,
			Subsystem: subsystem,
			Name:      "incidents_total",
			Help:      "Incident changes by kind (down, slo_burn_fast, slo_burn_slow) and transition (opened, resolved).",
		}, []string{"kind", "transition"}),
		ruleRuns: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: metrics.Namespace,
			Subsystem: subsystem,
			Name:      "rule_runs_total",
			Help:      "Rule evaluation rounds (burn rates, latency anomalies): completed, skipped (another worker holds the lock) or error.",
		}, []string{"result"}),
		ruleDuration: prometheus.NewHistogram(prometheus.HistogramOpts{
			Namespace: metrics.Namespace,
			Subsystem: subsystem,
			Name:      "rule_run_duration_seconds",
			Help:      "Duration of completed rule evaluation rounds.",
			Buckets:   []float64{0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10},
		}),
		baselineRefreshes: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: metrics.Namespace,
			Subsystem: subsystem,
			Name:      "latency_baseline_refreshes_total",
			Help:      "Hourly latency baseline refreshes: completed or error.",
		}, []string{"result"}),
		baselineDuration: prometheus.NewHistogram(prometheus.HistogramOpts{
			Namespace: metrics.Namespace,
			Subsystem: subsystem,
			Name:      "latency_baseline_refresh_duration_seconds",
			Help:      "Duration of completed latency baseline refreshes.",
			Buckets:   []float64{0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60},
		}),
		dailyRefreshes: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: metrics.Namespace,
			Subsystem: subsystem,
			Name:      "daily_checks_refreshes_total",
			Help:      "Refreshes of the status page's daily check counts (ADR-0013): completed or error.",
		}, []string{"result"}),
		// Not under the worker subsystem: named as in ADR-0016.
		suppressed: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: metrics.Namespace,
			Name:      "incidents_suppressed_total",
			Help:      "Incident openings skipped because the monitor was in a maintenance window (ADR-0016), by kind.",
		}, []string{"kind"}),
	}

	// Create every labelled series up front, so they are exported as 0
	// before the first event and rate() works from the start.
	for _, reason := range []string{failureLeaseLost, failureError} {
		m.failures.WithLabelValues(reason)
	}
	for _, status := range []domain.ProbeStatus{domain.ProbeStatusSuccess, domain.ProbeStatusFailure} {
		m.probes.WithLabelValues(string(status))
	}
	for _, kind := range domain.IncidentKinds {
		for _, transition := range []domain.IncidentTransition{domain.IncidentOpened, domain.IncidentResolved} {
			m.incidents.WithLabelValues(string(kind), string(transition))
		}
		m.suppressed.WithLabelValues(string(kind))
	}
	for _, result := range []string{ruleRunCompleted, ruleRunSkipped, ruleRunError} {
		m.ruleRuns.WithLabelValues(result)
	}
	for _, result := range []string{ruleRunCompleted, ruleRunError} {
		m.baselineRefreshes.WithLabelValues(result)
		m.dailyRefreshes.WithLabelValues(result)
	}

	if registerer != nil {
		registerer.MustRegister(
			m.claimed,
			m.reminders,
			m.info,
			m.claimErrors,
			m.failures,
			m.discarded,
			m.inFlight,
			m.lastPoll,
			m.probes,
			m.probeDuration,
			m.incidents,
			m.ruleRuns,
			m.ruleDuration,
			m.baselineRefreshes,
			m.baselineDuration,
			m.dailyRefreshes,
			m.suppressed,
		)
	}

	return m
}
