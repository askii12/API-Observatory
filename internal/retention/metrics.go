package retention

import (
	"github.com/prometheus/client_golang/prometheus"

	"github.com/askii12/api-observatory/internal/metrics"
)

// Tables for observatory_retention_deleted_rows_total.
const (
	TableProbeResults  = "probe_results"
	TableNotifications = "notifications"
	// TableLocations counts monitor_locations rows of locations inactive
	// for domain.LocationExpiry (ADR-0011).
	TableLocations = "monitor_locations"
	// TableDailyChecks counts daily check counts older than
	// domain.DailyChecksExpiry (ADR-0013).
	TableDailyChecks = "monitor_daily_checks"
	// TableMaintenance counts maintenance windows that ended more than
	// domain.MaintenanceExpiry ago (ADR-0016).
	TableMaintenance = "maintenance_windows"
	// TableAuditEvents counts audit events older than the audit log
	// retention (ADR-0020).
	TableAuditEvents = "audit_events"
)

// Results for observatory_retention_runs_total.
const (
	runCompleted = "completed"
	runSkipped   = "skipped"
	runError     = "error"
)

type Metrics struct {
	deleted     *prometheus.CounterVec
	runs        *prometheus.CounterVec
	lastSuccess prometheus.Gauge
}

// NewMetrics creates the pruner's collectors and registers them with
// registerer; with nil they work but are not exported.
func NewMetrics(registerer prometheus.Registerer) *Metrics {
	const subsystem = "retention"

	m := &Metrics{
		deleted: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: metrics.Namespace,
			Subsystem: subsystem,
			Name:      "deleted_rows_total",
			Help:      "Rows deleted because they outlived their retention, by table.",
		}, []string{"table"}),
		runs: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: metrics.Namespace,
			Subsystem: subsystem,
			Name:      "runs_total",
			Help:      "Pruning rounds: completed, skipped (another worker holds the lock) or error.",
		}, []string{"result"}),
		lastSuccess: prometheus.NewGauge(prometheus.GaugeOpts{
			Namespace: metrics.Namespace,
			Subsystem: subsystem,
			Name:      "last_success_timestamp_seconds",
			Help:      "Unix time of this worker's last completed pruning round; 0 if it has completed none.",
		}),
	}

	for _, t := range []string{TableProbeResults, TableNotifications, TableLocations, TableDailyChecks, TableMaintenance} {
		m.deleted.WithLabelValues(t)
	}
	for _, r := range []string{runCompleted, runSkipped, runError} {
		m.runs.WithLabelValues(r)
	}

	if registerer != nil {
		registerer.MustRegister(m.deleted, m.runs, m.lastSuccess)
	}
	return m
}
