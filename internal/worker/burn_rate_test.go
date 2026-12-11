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

type fakeBurnStore struct {
	locked     bool
	lockErr    error
	listErr    error
	candidates []domain.BurnCandidate
	applyErr   map[string]error
	applied    []domain.BurnDecision
	listedAt   time.Time
	unlocked   bool
}

func (f *fakeBurnStore) TryLock(context.Context) (func(), bool, error) {
	if f.lockErr != nil || f.locked {
		return nil, false, f.lockErr
	}
	return func() { f.unlocked = true }, true, nil
}

func (f *fakeBurnStore) ListCandidates(_ context.Context, now time.Time) ([]domain.BurnCandidate, error) {
	f.listedAt = now
	return f.candidates, f.listErr
}

func (f *fakeBurnStore) Apply(_ context.Context, d domain.BurnDecision, _ time.Time) (domain.IncidentChange, error) {
	if err := f.applyErr[d.MonitorID]; err != nil {
		return domain.IncidentChange{}, err
	}
	f.applied = append(f.applied, d)
	return domain.IncidentChange{Transition: d.Transition, IncidentID: "i-" + d.MonitorID, Notifications: 1}, nil
}

func newTestBurnEvaluator(t *testing.T, store *fakeBurnStore) (*BurnRateEvaluator, *Metrics) {
	t.Helper()
	metrics := NewMetrics(nil)
	e, err := NewBurnRateEvaluator(store, slog.New(slog.DiscardHandler), metrics)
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
	store := &fakeBurnStore{candidates: []domain.BurnCandidate{burning("hot"), recovered}}
	e, metrics := newTestBurnEvaluator(t, store)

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
	assertMetric(t, "completed runs", testutil.ToFloat64(metrics.burnRuns.WithLabelValues(burnRunCompleted)), 1)
}

func TestBurnRateEvaluatorSkipsWithoutLock(t *testing.T) {
	store := &fakeBurnStore{locked: true, candidates: []domain.BurnCandidate{burning("hot")}}
	e, metrics := newTestBurnEvaluator(t, store)

	if err := e.evaluate(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(store.applied) != 0 {
		t.Errorf("applied %+v without the lock", store.applied)
	}
	assertMetric(t, "skipped runs", testutil.ToFloat64(metrics.burnRuns.WithLabelValues(burnRunSkipped)), 1)
}

func TestBurnRateEvaluatorErrors(t *testing.T) {
	t.Run("one monitor failing does not stop the others", func(t *testing.T) {
		store := &fakeBurnStore{
			candidates: []domain.BurnCandidate{burning("broken"), burning("gone"), burning("ok")},
			applyErr:   map[string]error{"broken": errors.New("boom"), "gone": domain.ErrNotFound},
		}
		e, metrics := newTestBurnEvaluator(t, store)

		err := e.evaluate(context.Background())
		if err == nil || !errors.Is(err, store.applyErr["broken"]) {
			t.Errorf("err = %v, want the failure reported", err)
		}
		if len(store.applied) != 2 || store.applied[0].MonitorID != "ok" {
			t.Errorf("applied = %+v, want both levels of ok", store.applied)
		}
		assertMetric(t, "error runs", testutil.ToFloat64(metrics.burnRuns.WithLabelValues(burnRunError)), 1)
	})

	for name, store := range map[string]*fakeBurnStore{
		"lock": {lockErr: errors.New("db down")},
		"list": {listErr: errors.New("db down")},
	} {
		t.Run(name+" error", func(t *testing.T) {
			e, metrics := newTestBurnEvaluator(t, store)
			if err := e.evaluate(context.Background()); err == nil {
				t.Error("err = nil")
			}
			assertMetric(t, "error runs", testutil.ToFloat64(metrics.burnRuns.WithLabelValues(burnRunError)), 1)
		})
	}
}
