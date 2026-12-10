package notify

import (
	"github.com/prometheus/client_golang/prometheus"

	"github.com/askii12/api-observatory/internal/metrics"
)

// Delivery outcomes for observatory_notifier_deliveries_total.
const (
	outcomeSent   = "sent"
	outcomeRetry  = "retry"
	outcomeFailed = "failed"
)

// Reasons for observatory_notifier_record_failures_total.
const (
	recordLeaseLost = "lease_lost"
	recordError     = "error"
)

// Metrics holds the notifier's collectors. Like all metrics here, labels
// never identify a monitor or a channel (ADR-0003).
type Metrics struct {
	deliveries     *prometheus.CounterVec
	recordFailures *prometheus.CounterVec
	claimErrors    prometheus.Counter
	duration       prometheus.Histogram
}

// NewMetrics creates the notifier's collectors and registers them with
// registerer; with nil they work but are not exported.
func NewMetrics(registerer prometheus.Registerer) *Metrics {
	const subsystem = "notifier"

	m := &Metrics{
		deliveries: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: metrics.Namespace,
			Subsystem: subsystem,
			Name:      "deliveries_total",
			Help:      "Recorded delivery attempts by outcome: sent, retry (failed, retried later) or failed (given up).",
		}, []string{"outcome"}),
		recordFailures: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: metrics.Namespace,
			Subsystem: subsystem,
			Name:      "record_failures_total",
			Help:      "Delivery attempts whose outcome could not be recorded: lease_lost (another worker reclaimed the notification) or error.",
		}, []string{"reason"}),
		claimErrors: prometheus.NewCounter(prometheus.CounterOpts{
			Namespace: metrics.Namespace,
			Subsystem: subsystem,
			Name:      "claim_errors_total",
			Help:      "Failed attempts to claim due notifications, for example because PostgreSQL was unavailable.",
		}),
		duration: prometheus.NewHistogram(prometheus.HistogramOpts{
			Namespace: metrics.Namespace,
			Subsystem: subsystem,
			Name:      "delivery_duration_seconds",
			Help:      "Duration of webhook requests, failed ones included; bounded by the 10s delivery timeout.",
			Buckets:   []float64{0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10},
		}),
	}

	for _, outcome := range []string{outcomeSent, outcomeRetry, outcomeFailed} {
		m.deliveries.WithLabelValues(outcome)
	}
	for _, reason := range []string{recordLeaseLost, recordError} {
		m.recordFailures.WithLabelValues(reason)
	}

	if registerer != nil {
		registerer.MustRegister(m.deliveries, m.recordFailures, m.claimErrors, m.duration)
	}

	return m
}
