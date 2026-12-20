package worker

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/askii12/api-observatory/internal/domain"
)

type fakeRuleStore struct {
	locked     bool
	lockErr    error
	listErr    error
	candidates []domain.BurnCandidate
	applyErr   map[string]error
	applied    []domain.RuleDecision
	listedAt   time.Time
	unlocked   bool

	anomalies    []domain.AnomalyCandidate
	baselinesAt  time.Time
	hasBaselines bool
	refreshErr   error
	refreshes    int

	dailyErr       error
	dailyRefreshes []time.Time

	tls    []domain.TLSCandidate
	tlsErr error

	reminded    int
	reminderErr error
	remindedAt  []time.Time
}

func (f *fakeRuleStore) QueueReminders(_ context.Context, now time.Time) (int, int, error) {
	f.remindedAt = append(f.remindedAt, now)
	return f.reminded, f.reminded * 2, f.reminderErr
}

func (f *fakeRuleStore) TryLock(context.Context) (func(), bool, error) {
	if f.lockErr != nil || f.locked {
		return nil, false, f.lockErr
	}
	return func() { f.unlocked = true }, true, nil
}

func (f *fakeRuleStore) ListBurnCandidates(_ context.Context, now time.Time) ([]domain.BurnCandidate, error) {
	f.listedAt = now
	return f.candidates, f.listErr
}

func (f *fakeRuleStore) Apply(_ context.Context, d domain.RuleDecision, _ time.Time) (domain.IncidentChange, error) {
	if err := f.applyErr[d.MonitorID]; err != nil {
		return domain.IncidentChange{}, err
	}
	f.applied = append(f.applied, d)
	return domain.IncidentChange{Transition: d.Transition, IncidentID: "i-" + d.MonitorID, Notifications: 1}, nil
}

func newTestRuleEvaluator(t *testing.T, store *fakeRuleStore) (*RuleEvaluator, *Metrics) {
	t.Helper()
	metrics := NewMetrics(nil)
	e, err := NewRuleEvaluator(store, slog.New(slog.DiscardHandler), metrics)
	if err != nil {
		t.Fatal(err)
	}
	e.now = func() time.Time { return time.Date(2026, 12, 11, 12, 0, 30, 700, time.UTC) }
	return e, metrics
}

func burning(id string) domain.BurnCandidate {
	target := 99.9
	hot := domain.BurnCounts{Long: domain.CheckCounts{Total: 60, Failed: 30}, Short: domain.CheckCounts{Total: 5, Failed: 5}}
	return domain.BurnCandidate{MonitorID: id, SLOTarget: &target, AlertsEnabled: true, IntervalSeconds: 60, Counts: []domain.BurnCounts{hot, hot}}
}

func TestBurnRateEvaluatorAppliesDecisions(t *testing.T) {
	recovered := domain.BurnCandidate{MonitorID: "calm", Open: map[domain.IncidentKind]bool{domain.IncidentKindSLOBurnSlow: true}}
	store := &fakeRuleStore{candidates: []domain.BurnCandidate{burning("hot"), recovered}}
	e, metrics := newTestRuleEvaluator(t, store)

	if err := e.evaluate(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !store.listedAt.Equal(time.Date(2026, 12, 11, 12, 0, 30, 0, time.UTC)) || !store.unlocked {
		t.Errorf("listed at %s, unlocked %v", store.listedAt, store.unlocked)
	}
	if len(store.applied) != 3 {
		t.Fatalf("applied = %+v, want both hot levels opened and calm resolved", store.applied)
	}
	assertMetric(t, "fast opened", testutil.ToFloat64(metrics.incidents.WithLabelValues("slo_burn_fast", "opened")), 1)
	assertMetric(t, "slow opened", testutil.ToFloat64(metrics.incidents.WithLabelValues("slo_burn_slow", "opened")), 1)
	assertMetric(t, "slow resolved", testutil.ToFloat64(metrics.incidents.WithLabelValues("slo_burn_slow", "resolved")), 1)
	assertMetric(t, "completed runs", testutil.ToFloat64(metrics.ruleRuns.WithLabelValues(ruleRunCompleted)), 1)
}

func TestBurnRateEvaluatorSkipsWithoutLock(t *testing.T) {
	store := &fakeRuleStore{locked: true, candidates: []domain.BurnCandidate{burning("hot")}}
	e, metrics := newTestRuleEvaluator(t, store)

	if err := e.evaluate(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(store.applied) != 0 {
		t.Errorf("applied %+v without the lock", store.applied)
	}
	assertMetric(t, "skipped runs", testutil.ToFloat64(metrics.ruleRuns.WithLabelValues(ruleRunSkipped)), 1)
}

func TestBurnRateEvaluatorErrors(t *testing.T) {
	t.Run("one monitor failing does not stop the others", func(t *testing.T) {
		store := &fakeRuleStore{
			candidates: []domain.BurnCandidate{burning("broken"), burning("gone"), burning("ok")},
			applyErr:   map[string]error{"broken": errors.New("boom"), "gone": domain.ErrNotFound},
		}
		e, metrics := newTestRuleEvaluator(t, store)

		err := e.evaluate(context.Background())
		if err == nil || !errors.Is(err, store.applyErr["broken"]) {
			t.Errorf("err = %v, want the failure reported", err)
		}
		if len(store.applied) != 2 || store.applied[0].MonitorID != "ok" {
			t.Errorf("applied = %+v, want both levels of ok", store.applied)
		}
		assertMetric(t, "error runs", testutil.ToFloat64(metrics.ruleRuns.WithLabelValues(ruleRunError)), 1)
	})

	for name, store := range map[string]*fakeRuleStore{
		"lock": {lockErr: errors.New("db down")},
		"list": {listErr: errors.New("db down")},
	} {
		t.Run(name+" error", func(t *testing.T) {
			e, metrics := newTestRuleEvaluator(t, store)
			if err := e.evaluate(context.Background()); err == nil {
				t.Error("err = nil")
			}
			assertMetric(t, "error runs", testutil.ToFloat64(metrics.ruleRuns.WithLabelValues(ruleRunError)), 1)
		})
	}
}

func (f *fakeRuleStore) BaselinesComputedAt(context.Context) (time.Time, bool, error) {
	return f.baselinesAt, f.hasBaselines, nil
}

func (f *fakeRuleStore) RefreshLatencyBaselines(_ context.Context, now time.Time) (int, error) {
	if f.refreshErr != nil {
		return 0, f.refreshErr
	}
	f.refreshes++
	f.baselinesAt, f.hasBaselines = now, true
	return 1, nil
}

func (f *fakeRuleStore) RefreshDailyChecks(_ context.Context, now time.Time) (int, error) {
	if f.dailyErr != nil {
		return 0, f.dailyErr
	}
	f.dailyRefreshes = append(f.dailyRefreshes, now)
	return 2, nil
}

func (f *fakeRuleStore) ListAnomalyCandidates(context.Context, time.Time) ([]domain.AnomalyCandidate, error) {
	return f.anomalies, nil
}

func (f *fakeRuleStore) ListTLSCandidates(context.Context, time.Time) ([]domain.TLSCandidate, error) {
	return f.tls, f.tlsErr
}

func TestRuleEvaluatorLatencyAnomalies(t *testing.T) {
	now := time.Date(2026, 12, 11, 12, 0, 30, 0, time.UTC)
	slow := 900.0
	store := &fakeRuleStore{anomalies: []domain.AnomalyCandidate{{
		MonitorID: "slow", Enabled: true, AlertsEnabled: true, IntervalSeconds: 60,
		Baseline:       &domain.LatencyBaseline{MedianMs: 100, MADMs: 5, SampleCount: 1000, ComputedAt: now},
		RecentMedianMs: &slow, RecentCount: 15,
	}}}
	e, metrics := newTestRuleEvaluator(t, store)

	if err := e.evaluate(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(store.applied) != 1 || store.applied[0].Kind != domain.IncidentKindLatencyAnomaly || store.applied[0].Transition != domain.IncidentOpened {
		t.Errorf("applied = %+v, want the anomaly opened", store.applied)
	}
	assertMetric(t, "anomaly opened", testutil.ToFloat64(metrics.incidents.WithLabelValues("latency_anomaly", "opened")), 1)
}

func TestRuleEvaluatorRefreshesBaselinesHourly(t *testing.T) {
	store := &fakeRuleStore{}
	e, metrics := newTestRuleEvaluator(t, store)
	clock := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	e.now = func() time.Time { return clock }

	for _, step := range []struct {
		advance time.Duration
		want    int
	}{
		{0, 1},                // none yet
		{time.Minute, 1},      // fresh
		{59 * time.Minute, 2}, // an hour old
		{30 * time.Minute, 2},
	} {
		clock = clock.Add(step.advance)
		if err := e.evaluate(context.Background()); err != nil {
			t.Fatal(err)
		}
		if store.refreshes != step.want {
			t.Errorf("at %s: %d refreshes, want %d", clock.Format(time.TimeOnly), store.refreshes, step.want)
		}
	}
	assertMetric(t, "refreshes", testutil.ToFloat64(metrics.baselineRefreshes.WithLabelValues(ruleRunCompleted)), 2)

	// Refreshed by another worker half an hour ago: not again.
	other := &fakeRuleStore{baselinesAt: clock.Add(-30 * time.Minute), hasBaselines: true}
	e2, _ := newTestRuleEvaluator(t, other)
	e2.now = func() time.Time { return clock }
	if err := e2.evaluate(context.Background()); err != nil || other.refreshes != 0 {
		t.Errorf("fresh baselines from another worker: %d refreshes, %v", other.refreshes, err)
	}

	// A failed refresh is reported, and burn rates are still evaluated.
	failing := &fakeRuleStore{refreshErr: errors.New("timeout"), candidates: []domain.BurnCandidate{burning("hot")}}
	e3, m3 := newTestRuleEvaluator(t, failing)
	if err := e3.evaluate(context.Background()); err == nil || len(failing.applied) != 2 {
		t.Errorf("failed refresh: err %v, applied %d; want an error and both burn levels", err, len(failing.applied))
	}
	assertMetric(t, "refresh errors", testutil.ToFloat64(m3.baselineRefreshes.WithLabelValues(ruleRunError)), 1)
}

func TestRuleEvaluatorRefreshesDailyChecks(t *testing.T) {
	store := &fakeRuleStore{}
	e, metrics := newTestRuleEvaluator(t, store)
	clock := time.Date(2026, 12, 11, 23, 55, 0, 0, time.UTC)
	e.now = func() time.Time { return clock }

	for _, step := range []struct {
		advance time.Duration
		want    int
	}{
		{0, 1},
		{time.Minute, 1},
		{9 * time.Minute, 2}, // ten minutes on, past midnight
		{5 * time.Minute, 2},
	} {
		clock = clock.Add(step.advance)
		if err := e.evaluate(context.Background()); err != nil {
			t.Fatal(err)
		}
		if len(store.dailyRefreshes) != step.want {
			t.Errorf("at %s: %d refreshes, want %d", clock.Format(time.TimeOnly), len(store.dailyRefreshes), step.want)
		}
	}
	assertMetric(t, "daily refreshes", testutil.ToFloat64(metrics.dailyRefreshes.WithLabelValues(ruleRunCompleted)), 2)

	// A failed refresh is reported, retried next round, and rules still run.
	failing := &fakeRuleStore{dailyErr: errors.New("timeout"), candidates: []domain.BurnCandidate{burning("hot")}}
	e2, m2 := newTestRuleEvaluator(t, failing)
	if err := e2.evaluate(context.Background()); err == nil || len(failing.applied) != 2 {
		t.Errorf("failed refresh: err %v, applied %d", err, len(failing.applied))
	}
	assertMetric(t, "daily refresh errors", testutil.ToFloat64(m2.dailyRefreshes.WithLabelValues(ruleRunError)), 1)
	failing.dailyErr = nil
	if err := e2.evaluate(context.Background()); err != nil || len(failing.dailyRefreshes) != 1 {
		t.Errorf("retry: %v, %d refreshes", err, len(failing.dailyRefreshes))
	}
}

func TestRuleEvaluatorTLSExpiry(t *testing.T) {
	now := time.Date(2026, 12, 11, 12, 0, 30, 0, time.UTC)
	soon := now.Add(5 * 24 * time.Hour)
	later := now.Add(60 * 24 * time.Hour)
	store := &fakeRuleStore{tls: []domain.TLSCandidate{
		{MonitorID: "soon", Enabled: true, AlertsEnabled: true, ExpiryDays: 14, ExpiresAt: &soon},
		{MonitorID: "renewed", Enabled: true, AlertsEnabled: true, ExpiryDays: 14, ExpiresAt: &later, Open: true},
		{MonitorID: "fine", Enabled: true, AlertsEnabled: true, ExpiryDays: 14, ExpiresAt: &later},
	}}
	e, _ := newTestRuleEvaluator(t, store)

	if err := e.evaluate(context.Background()); err != nil {
		t.Fatal(err)
	}
	got := map[string]domain.IncidentTransition{}
	for _, d := range store.applied {
		if d.Kind != domain.IncidentKindTLSExpiry {
			t.Errorf("unexpected decision %+v", d)
		}
		got[d.MonitorID] = d.Transition
	}
	if len(got) != 2 || got["soon"] != domain.IncidentOpened || got["renewed"] != domain.IncidentResolved {
		t.Errorf("applied = %+v", store.applied)
	}
}

func TestRuleEvaluatorTLSListErrorDoesNotStopOthers(t *testing.T) {
	now := time.Date(2026, 12, 11, 12, 0, 30, 0, time.UTC)
	slow := 900.0
	store := &fakeRuleStore{
		tlsErr: errors.New("boom"),
		anomalies: []domain.AnomalyCandidate{{
			MonitorID: "slow", Enabled: true, AlertsEnabled: true, IntervalSeconds: 60,
			Baseline:       &domain.LatencyBaseline{MedianMs: 100, MADMs: 5, SampleCount: 1000, ComputedAt: now},
			RecentMedianMs: &slow, RecentCount: 15,
		}},
	}
	e, _ := newTestRuleEvaluator(t, store)

	if err := e.evaluate(context.Background()); err == nil {
		t.Fatal("expected the TLS list error")
	}
	if len(store.applied) != 1 || store.applied[0].Kind != domain.IncidentKindLatencyAnomaly {
		t.Errorf("applied = %+v", store.applied)
	}
}

func TestRuleEvaluatorQueuesReminders(t *testing.T) {
	store := &fakeRuleStore{reminded: 2}
	evaluator, metrics := newTestRuleEvaluator(t, store)
	if err := evaluator.evaluate(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(store.remindedAt) != 1 {
		t.Fatalf("QueueReminders called %d times", len(store.remindedAt))
	}
	assertMetric(t, "reminders", testutil.ToFloat64(metrics.reminders), 2)

	// A failure fails the round but not the other rules.
	store.reminderErr = errors.New("database down")
	store.reminded = 0
	if err := evaluator.evaluate(context.Background()); err == nil {
		t.Error("evaluate succeeded despite the reminder error")
	}
	assertMetric(t, "error runs", testutil.ToFloat64(metrics.ruleRuns.WithLabelValues(ruleRunError)), 1)

	// Without the lock nothing is queued.
	store.locked, store.reminderErr = true, nil
	_ = evaluator.evaluate(context.Background())
	if len(store.remindedAt) != 2 {
		t.Errorf("QueueReminders called without the lock: %d", len(store.remindedAt))
	}
}
