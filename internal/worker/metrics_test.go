package worker

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"

	"github.com/askii12/api-observatory/internal/domain"
)

func TestPollRecordsMetrics(t *testing.T) {
	monitors := []domain.Monitor{{ID: "ok"}, {ID: "lost"}, {ID: "broken"}}

	claimer := &fakeClaimer{
		claimFn: func(context.Context, string, int, time.Duration) ([]domain.Monitor, error) {
			return monitors, nil
		},
		completeFn: func(_ context.Context, monitorID, _ string) error {
			if monitorID == "lost" {
				return domain.ErrLeaseLost
			}
			return nil
		},
		releaseFn: func(context.Context, string, string, time.Duration) error {
			return nil
		},
	}

	handler := &fakeHandler{
		handleFn: func(_ context.Context, monitor domain.Monitor) error {
			if monitor.ID == "broken" {
				return errors.New("save failed")
			}
			return nil
		},
	}

	metrics := NewMetrics(prometheus.NewRegistry())

	worker, err := New(testConfig(), claimer, handler, nil, metrics)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	if err := worker.poll(context.Background(), context.Background()); err != nil {
		t.Fatalf("poll() error = %v", err)
	}

	assertMetric(t, "claimed", testutil.ToFloat64(metrics.claimed), 3)
	assertMetric(t, "lease_lost failures", testutil.ToFloat64(metrics.failures.WithLabelValues(failureLeaseLost)), 1)
	assertMetric(t, "error failures", testutil.ToFloat64(metrics.failures.WithLabelValues(failureError)), 1)
	assertMetric(t, "in flight after poll", testutil.ToFloat64(metrics.inFlight), 0)
}

func TestPollCountsClaimErrors(t *testing.T) {
	claimer := &fakeClaimer{
		claimFn: func(context.Context, string, int, time.Duration) ([]domain.Monitor, error) {
			return nil, errors.New("database unavailable")
		},
	}

	metrics := NewMetrics(prometheus.NewRegistry())

	worker, err := New(testConfig(), claimer, &fakeHandler{}, nil, metrics)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	if err := worker.poll(context.Background(), context.Background()); err == nil {
		t.Fatal("poll() error = nil, want claim error")
	}

	assertMetric(t, "claim errors", testutil.ToFloat64(metrics.claimErrors), 1)
	assertMetric(t, "claimed", testutil.ToFloat64(metrics.claimed), 0)
}

func TestProbeHandlerRecordsProbeMetrics(t *testing.T) {
	engine := &fakeProbeEngine{
		checkFn: func(_ context.Context, monitor domain.Monitor) domain.ProbeResult {
			return domain.ProbeResult{MonitorID: monitor.ID, Status: domain.ProbeStatusFailure}
		},
	}
	repository := &fakeProbeResultRepository{
		createFn: func(context.Context, domain.ProbeResult) error { return nil },
	}

	registry := prometheus.NewRegistry()
	metrics := NewMetrics(registry)

	handler, err := NewProbeHandler(engine, repository, domain.DefaultLocation, metrics)
	if err != nil {
		t.Fatalf("NewProbeHandler() error = %v", err)
	}

	if err := handler.Handle(context.Background(), domain.Monitor{ID: "monitor-1"}); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}

	assertMetric(t, "failed probes", testutil.ToFloat64(metrics.probes.WithLabelValues("failure")), 1)
	assertMetric(t, "successful probes", testutil.ToFloat64(metrics.probes.WithLabelValues("success")), 0)

	// One observation in the duration histogram.
	expected := `
# HELP observatory_worker_probes_total Completed probes by result: success or failure of the monitored endpoint.
# TYPE observatory_worker_probes_total counter
observatory_worker_probes_total{result="failure"} 1
observatory_worker_probes_total{result="success"} 0
`
	if err := testutil.GatherAndCompare(registry, strings.NewReader(expected), "observatory_worker_probes_total"); err != nil {
		t.Errorf("exported probes_total: %v", err)
	}
	if got := testutil.CollectAndCount(metrics.probeDuration); got != 1 {
		t.Errorf("probe duration series = %d, want 1", got)
	}
}

// Metric names and labels are part of the contract with dashboards and
// alerts: renaming one silently breaks them.
func TestMetricNames(t *testing.T) {
	registry := prometheus.NewRegistry()
	NewMetrics(registry)

	families, err := registry.Gather()
	if err != nil {
		t.Fatalf("Gather() error = %v", err)
	}

	got := map[string]bool{}
	for _, family := range families {
		got[family.GetName()] = true
	}

	for _, name := range []string{
		"observatory_worker_monitors_claimed_total",
		"observatory_worker_claim_errors_total",
		"observatory_worker_monitor_failures_total",
		"observatory_worker_results_discarded_total",
		"observatory_worker_monitors_in_flight",
		"observatory_worker_last_poll_timestamp_seconds",
		"observatory_worker_probes_total",
		"observatory_worker_probe_duration_seconds",
	} {
		if !got[name] {
			t.Errorf("metric %s is not registered", name)
		}
	}
}

func TestCheckHealth(t *testing.T) {
	config := testConfig() // PollInterval 1s + LeaseDuration 1m

	worker, err := New(config, &fakeClaimer{}, &fakeHandler{}, nil, nil)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	now := time.Now()

	if err := worker.CheckHealth(now); err != nil {
		t.Errorf("CheckHealth() right after New = %v, want nil", err)
	}

	limit := config.PollInterval + config.LeaseDuration

	if err := worker.CheckHealth(now.Add(limit - time.Second)); err != nil {
		t.Errorf("CheckHealth() within the limit = %v, want nil", err)
	}

	if err := worker.CheckHealth(now.Add(limit + time.Second)); err == nil {
		t.Error("CheckHealth() after the limit = nil, want error")
	}

	worker.recordPoll(now.Add(limit))
	if err := worker.CheckHealth(now.Add(limit + time.Second)); err != nil {
		t.Errorf("CheckHealth() after a new poll = %v, want nil", err)
	}
}

// A poll that fails still proves the loop is running.
func TestRunRecordsFailedPollsAsActivity(t *testing.T) {
	claimer := &fakeClaimer{
		claimFn: func(context.Context, string, int, time.Duration) ([]domain.Monitor, error) {
			return nil, errors.New("database unavailable")
		},
	}

	metrics := NewMetrics(prometheus.NewRegistry())

	worker, err := New(testConfig(), claimer, &fakeHandler{}, slog.New(slog.DiscardHandler), metrics)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	stale := time.Now().Add(-time.Hour)
	worker.recordPoll(stale)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- worker.Run(ctx) }()

	deadline := time.Now().Add(testWait)
	for testutil.ToFloat64(metrics.claimErrors) < 1 {
		if time.Now().After(deadline) {
			t.Fatal("first poll did not run")
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Run() error = %v", err)
	}

	if err := worker.CheckHealth(time.Now()); err != nil {
		t.Errorf("CheckHealth() after a failed poll = %v, want nil", err)
	}
	if got := testutil.ToFloat64(metrics.lastPoll); got <= float64(stale.Unix()) {
		t.Errorf("last poll gauge = %v, want later than %d", got, stale.Unix())
	}
}

func assertMetric(t *testing.T, name string, got, want float64) {
	t.Helper()
	if got != want {
		t.Errorf("%s = %v, want %v", name, got, want)
	}
}

func TestProbeHandlerCountsIncidentsAndAnnotatesSpan(t *testing.T) {
	for _, transition := range []domain.IncidentTransition{domain.IncidentOpened, domain.IncidentResolved, domain.IncidentUnchanged} {
		t.Run(string(transition)+"_", func(t *testing.T) {
			metrics := NewMetrics(nil)
			recorder, tracer := newSpanRecorder(t)
			results := &fakeProbeResultRepository{
				createFn: func(context.Context, domain.ProbeResult) error { return nil },
				change:   domain.IncidentChange{Transition: transition, IncidentID: "incident-1", Notifications: 2},
			}
			engine := &fakeProbeEngine{checkFn: func(context.Context, domain.Monitor) domain.ProbeResult {
				return domain.ProbeResult{Status: domain.ProbeStatusFailure}
			}}
			handler, err := NewProbeHandler(engine, results, domain.DefaultLocation, metrics)
			if err != nil {
				t.Fatal(err)
			}

			ctx, span := tracer.Start(context.Background(), "process monitor")
			if err := handler.Handle(ctx, domain.Monitor{ID: "monitor-1"}); err != nil {
				t.Fatal(err)
			}
			span.End()

			for _, counted := range []domain.IncidentTransition{domain.IncidentOpened, domain.IncidentResolved} {
				want := 0.0
				if counted == transition {
					want = 1
				}
				assertMetric(t, "incidents "+string(counted), testutil.ToFloat64(metrics.incidents.WithLabelValues(string(domain.IncidentKindDown), string(counted))), want)
			}

			var parent sdktrace.ReadOnlySpan
			for _, s := range recorder.Ended() {
				if s.Name() == "process monitor" {
					parent = s
				}
			}
			value, ok := spanAttribute(parent, "incident.transition")
			if transition == domain.IncidentUnchanged {
				if ok {
					t.Errorf("incident.transition = %v on an unchanged result", value)
				}
				return
			}
			if !ok || value.AsString() != string(transition) {
				t.Errorf("incident.transition = %v, want %s", value, transition)
			}
			if id, _ := spanAttribute(parent, "incident.id"); id.AsString() != "incident-1" {
				t.Errorf("incident.id = %v", id)
			}
		})
	}
}

func TestProbeHandlerCountsSuppressedIncidents(t *testing.T) {
	metrics := NewMetrics(nil)
	results := &fakeProbeResultRepository{
		createFn: func(context.Context, domain.ProbeResult) error { return nil },
		change:   domain.IncidentChange{Suppressed: true},
	}
	engine := &fakeProbeEngine{checkFn: func(context.Context, domain.Monitor) domain.ProbeResult {
		return domain.ProbeResult{Status: domain.ProbeStatusFailure}
	}}
	handler, err := NewProbeHandler(engine, results, domain.DefaultLocation, metrics)
	if err != nil {
		t.Fatal(err)
	}
	if err := handler.Handle(context.Background(), domain.Monitor{ID: "monitor-1"}); err != nil {
		t.Fatal(err)
	}
	assertMetric(t, "suppressed down", testutil.ToFloat64(metrics.suppressed.WithLabelValues(string(domain.IncidentKindDown))), 1)
	assertMetric(t, "opened down", testutil.ToFloat64(metrics.incidents.WithLabelValues(string(domain.IncidentKindDown), string(domain.IncidentOpened))), 0)
}
