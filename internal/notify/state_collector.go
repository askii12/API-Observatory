package notify

import (
	"context"
	"log/slog"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/askii12/api-observatory/internal/domain"
	"github.com/askii12/api-observatory/internal/metrics"
)

// stateTimeout bounds the query behind one scrape.
const stateTimeout = 2 * time.Second

// StateCollector exports the alerting state read from PostgreSQL at scrape
// time. Every worker exports the same, global values: aggregate them with
// max(), not sum().
//
// If the query fails, the gauges are left out of that scrape and
// observatory_alerting_state_errors_total grows. Reporting the error to
// Prometheus instead would fail the whole scrape, other metrics included.
type StateCollector struct {
	read   func(ctx context.Context) (domain.AlertingState, error)
	logger *slog.Logger

	openIncidents *prometheus.Desc
	pending       *prometheus.Desc
	overdue       *prometheus.Desc
	errors        prometheus.Counter
}

func NewStateCollector(read func(ctx context.Context) (domain.AlertingState, error), logger *slog.Logger) *StateCollector {
	return &StateCollector{
		read:   read,
		logger: logger,
		openIncidents: prometheus.NewDesc(
			prometheus.BuildFQName(metrics.Namespace, "", "incidents_open"),
			"Incidents currently open, across all monitors.",
			nil, nil,
		),
		pending: prometheus.NewDesc(
			prometheus.BuildFQName(metrics.Namespace, "", "notifications_pending"),
			"Notifications not yet delivered or given up, including those waiting for a scheduled retry.",
			nil, nil,
		),
		overdue: prometheus.NewDesc(
			prometheus.BuildFQName(metrics.Namespace, "", "notifications_overdue_seconds"),
			"How long the most overdue pending notification has been due; 0 when none is. Grows when delivery stalls.",
			nil, nil,
		),
		errors: prometheus.NewCounter(prometheus.CounterOpts{
			Namespace: metrics.Namespace,
			Name:      "alerting_state_errors_total",
			Help:      "Scrapes in which the alerting state could not be read from PostgreSQL.",
		}),
	}
}

func (c *StateCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- c.openIncidents
	ch <- c.pending
	ch <- c.overdue
	c.errors.Describe(ch)
}

func (c *StateCollector) Collect(ch chan<- prometheus.Metric) {
	ctx, cancel := context.WithTimeout(context.Background(), stateTimeout)
	defer cancel()

	state, err := c.read(ctx)
	if err != nil {
		c.errors.Inc()
		c.logger.Warn("read alerting state for metrics failed", "error", err)
	} else {
		ch <- prometheus.MustNewConstMetric(c.openIncidents, prometheus.GaugeValue, float64(state.OpenIncidents))
		ch <- prometheus.MustNewConstMetric(c.pending, prometheus.GaugeValue, float64(state.PendingNotifications))
		ch <- prometheus.MustNewConstMetric(c.overdue, prometheus.GaugeValue, state.OverdueAge.Seconds())
	}

	c.errors.Collect(ch)
}
