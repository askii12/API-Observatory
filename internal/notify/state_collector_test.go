package notify

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/askii12/api-observatory/internal/domain"
)

func TestStateCollector(t *testing.T) {
	collector := NewStateCollector(func(context.Context) (domain.AlertingState, error) {
		return domain.AlertingState{OpenIncidents: 2, PendingNotifications: 5, OverdueAge: 90 * time.Second}, nil
	}, slog.New(slog.DiscardHandler))

	registry := prometheus.NewPedanticRegistry()
	registry.MustRegister(collector)

	want := `
# HELP observatory_incidents_open Incidents currently open, across all monitors.
# TYPE observatory_incidents_open gauge
observatory_incidents_open 2
# HELP observatory_notifications_overdue_seconds How long the most overdue pending notification has been due; 0 when none is. Grows when delivery stalls.
# TYPE observatory_notifications_overdue_seconds gauge
observatory_notifications_overdue_seconds 90
# HELP observatory_notifications_pending Notifications not yet delivered or given up, including those waiting for a scheduled retry.
# TYPE observatory_notifications_pending gauge
observatory_notifications_pending 5
# HELP observatory_alerting_state_errors_total Scrapes in which the alerting state could not be read from PostgreSQL.
# TYPE observatory_alerting_state_errors_total counter
observatory_alerting_state_errors_total 0
`
	if err := testutil.GatherAndCompare(registry, strings.NewReader(want)); err != nil {
		t.Error(err)
	}
}

// A database error leaves the gauges out but does not fail the scrape:
// other collectors in the registry are still exported.
func TestStateCollectorDatabaseError(t *testing.T) {
	var deadline time.Time
	collector := NewStateCollector(func(ctx context.Context) (domain.AlertingState, error) {
		deadline, _ = ctx.Deadline()
		return domain.AlertingState{}, errors.New("database unavailable")
	}, slog.New(slog.DiscardHandler))

	other := prometheus.NewCounter(prometheus.CounterOpts{Name: "other_total", Help: "Another collector."})
	registry := prometheus.NewPedanticRegistry()
	registry.MustRegister(collector, other)

	families, err := registry.Gather()
	if err != nil {
		t.Fatalf("Gather() error = %v, want the scrape to succeed", err)
	}
	names := map[string]bool{}
	for _, family := range families {
		names[family.GetName()] = true
	}
	if names["observatory_incidents_open"] || !names["other_total"] || !names["observatory_alerting_state_errors_total"] {
		t.Errorf("exported = %v", names)
	}
	if got := testutil.ToFloat64(collector.errors); got != 1 {
		t.Errorf("errors = %v, want 1", got)
	}
	if time.Until(deadline) > stateTimeout || deadline.IsZero() {
		t.Errorf("query deadline = %v, want within %v", deadline, stateTimeout)
	}
}
