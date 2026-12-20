package retention

import (
	"context"
	"errors"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/askii12/api-observatory/internal/domain"
)

type deleteCall struct {
	table  string
	cutoff time.Time
	limit  int
}

type fakeStore struct {
	locked   bool // another worker holds the lock
	lockErr  error
	unlocked atomic.Int32

	// remaining rows past retention, per table; deleteErr fails a table.
	remaining map[string]int
	deleteErr map[string]error
	calls     []deleteCall
}

func (f *fakeStore) TryLock(context.Context) (func(), bool, error) {
	if f.lockErr != nil || f.locked {
		return nil, false, f.lockErr
	}
	return func() { f.unlocked.Add(1) }, true, nil
}

func (f *fakeStore) del(table string, cutoff time.Time, limit int) (int, error) {
	f.calls = append(f.calls, deleteCall{table, cutoff, limit})
	if err := f.deleteErr[table]; err != nil {
		return 0, err
	}
	n := min(f.remaining[table], limit)
	f.remaining[table] -= n
	return n, nil
}

func (f *fakeStore) DeleteProbeResultsBefore(_ context.Context, cutoff time.Time, limit int) (int, error) {
	return f.del(TableProbeResults, cutoff, limit)
}

func (f *fakeStore) DeleteLocationsInactiveSince(_ context.Context, cutoff time.Time, limit int) (int, error) {
	return f.del(TableLocations, cutoff, limit)
}

func (f *fakeStore) DeleteDailyChecksBefore(_ context.Context, cutoff time.Time, limit int) (int, error) {
	return f.del(TableDailyChecks, cutoff, limit)
}

func (f *fakeStore) DeleteMaintenanceEndedBefore(_ context.Context, cutoff time.Time, limit int) (int, error) {
	return f.del(TableMaintenance, cutoff, limit)
}

func (f *fakeStore) DeleteAuditEventsBefore(_ context.Context, cutoff time.Time, limit int) (int, error) {
	return f.del(TableAuditEvents, cutoff, limit)
}

func (f *fakeStore) DeleteSettledNotificationsBefore(_ context.Context, cutoff time.Time, limit int) (int, error) {
	return f.del(TableNotifications, cutoff, limit)
}

var fixedNow = time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

func newTestPruner(t *testing.T, store *fakeStore, config Config) (*Pruner, *Metrics) {
	t.Helper()
	metrics := NewMetrics(nil)
	p, err := NewPruner(store, config, slog.New(slog.DiscardHandler), metrics)
	if err != nil {
		t.Fatalf("NewPruner() error = %v", err)
	}
	p.now = func() time.Time { return fixedNow }
	return p, metrics
}

func TestPrunerDeletesInBatches(t *testing.T) {
	store := &fakeStore{remaining: map[string]int{
		TableProbeResults:  2*BatchSize + 5,
		TableNotifications: 3,
	}}
	p, metrics := newTestPruner(t, store, Config{ProbeResults: 30 * 24 * time.Hour, Notifications: 10 * 24 * time.Hour})

	if err := p.prune(context.Background()); err != nil {
		t.Fatalf("prune() error = %v", err)
	}

	// Three batches for results (the third is short), one for notifications,
	// one for inactive locations, one for daily checks, one for maintenance
	// windows.
	if len(store.calls) != 7 {
		t.Fatalf("calls = %+v, want 3 + 1 + 1 + 1 + 1", store.calls)
	}
	for i, call := range store.calls {
		want := fixedNow.Add(-30 * 24 * time.Hour)
		switch call.table {
		case TableNotifications:
			want = fixedNow.Add(-10 * 24 * time.Hour)
		case TableLocations:
			want = fixedNow.Add(-domain.LocationExpiry)
		case TableDailyChecks:
			want = fixedNow.Add(-domain.DailyChecksExpiry)
		case TableMaintenance:
			want = fixedNow.Add(-domain.MaintenanceExpiry)
		}
		if !call.cutoff.Equal(want) || call.limit != BatchSize {
			t.Errorf("call %d = %+v, want cutoff %v, limit %d", i, call, want, BatchSize)
		}
	}
	if store.remaining[TableProbeResults] != 0 || store.remaining[TableNotifications] != 0 {
		t.Errorf("remaining = %v", store.remaining)
	}
	if store.unlocked.Load() != 1 {
		t.Errorf("unlocked %d times, want 1", store.unlocked.Load())
	}

	if got := testutil.ToFloat64(metrics.deleted.WithLabelValues(TableProbeResults)); got != 2*BatchSize+5 {
		t.Errorf("deleted{probe_results} = %v", got)
	}
	if got := testutil.ToFloat64(metrics.deleted.WithLabelValues(TableNotifications)); got != 3 {
		t.Errorf("deleted{notifications} = %v", got)
	}
	if got := testutil.ToFloat64(metrics.runs.WithLabelValues(runCompleted)); got != 1 {
		t.Errorf("runs{completed} = %v", got)
	}
	if testutil.ToFloat64(metrics.lastSuccess) == 0 {
		t.Error("last success timestamp not set")
	}
}

func TestPrunerSkipsDisabledTable(t *testing.T) {
	store := &fakeStore{remaining: map[string]int{TableProbeResults: 10, TableNotifications: 10}}
	p, _ := newTestPruner(t, store, Config{ProbeResults: 0, Notifications: time.Hour})

	if err := p.prune(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, call := range store.calls {
		if call.table == TableProbeResults {
			t.Fatal("probe results were pruned with retention 0 (keep forever)")
		}
	}
	if store.remaining[TableProbeResults] != 10 {
		t.Errorf("probe results remaining = %d, want all 10 kept", store.remaining[TableProbeResults])
	}
}

func TestPrunerSkipsWhenAnotherWorkerHoldsTheLock(t *testing.T) {
	store := &fakeStore{locked: true, remaining: map[string]int{TableProbeResults: 10}}
	p, metrics := newTestPruner(t, store, DefaultConfig())

	if err := p.prune(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(store.calls) != 0 {
		t.Errorf("deleted without the lock: %+v", store.calls)
	}
	if got := testutil.ToFloat64(metrics.runs.WithLabelValues(runSkipped)); got != 1 {
		t.Errorf("runs{skipped} = %v", got)
	}
}

func TestPrunerErrors(t *testing.T) {
	t.Run("lock", func(t *testing.T) {
		store := &fakeStore{lockErr: errors.New("database unavailable")}
		p, metrics := newTestPruner(t, store, DefaultConfig())
		if err := p.prune(context.Background()); err == nil {
			t.Fatal("prune() = nil, want the lock error")
		}
		if got := testutil.ToFloat64(metrics.runs.WithLabelValues(runError)); got != 1 {
			t.Errorf("runs{error} = %v", got)
		}
	})

	t.Run("delete", func(t *testing.T) {
		store := &fakeStore{
			remaining: map[string]int{TableNotifications: 5},
			deleteErr: map[string]error{TableProbeResults: errors.New("statement timeout")},
		}
		p, metrics := newTestPruner(t, store, DefaultConfig())
		if err := p.prune(context.Background()); err == nil {
			t.Fatal("prune() = nil, want the delete error")
		}
		if store.unlocked.Load() != 1 {
			t.Errorf("lock not released after an error (unlocked %d)", store.unlocked.Load())
		}
		if got := testutil.ToFloat64(metrics.runs.WithLabelValues(runError)); got != 1 {
			t.Errorf("runs{error} = %v", got)
		}
		if testutil.ToFloat64(metrics.lastSuccess) != 0 {
			t.Error("last success set after a failed round")
		}
	})
}

func TestPrunerRunPrunesAtStartup(t *testing.T) {
	store := &fakeStore{remaining: map[string]int{TableProbeResults: 1}}
	p, _ := newTestPruner(t, store, DefaultConfig())

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { p.Run(ctx); close(done) }()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if store.unlocked.Load() == 1 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-done

	if store.remaining[TableProbeResults] != 0 {
		t.Error("Run did not prune at startup")
	}
}

func TestConfigValidate(t *testing.T) {
	day := 24 * time.Hour
	for _, tt := range []struct {
		config Config
		valid  bool
	}{
		{DefaultConfig(), true},
		{Config{ProbeResults: 0, Notifications: 0}, true},
		{Config{ProbeResults: 7 * day, Notifications: time.Hour}, true},
		{Config{ProbeResults: 6 * day, Notifications: day}, false},
		{Config{ProbeResults: -day, Notifications: day}, false},
		{Config{ProbeResults: 30 * day, Notifications: -time.Hour}, false},
	} {
		if err := tt.config.Validate(); (err == nil) != tt.valid {
			t.Errorf("%+v: Validate() = %v, want valid %v", tt.config, err, tt.valid)
		}
	}

	if _, err := NewPruner(&fakeStore{}, Config{ProbeResults: day}, slog.New(slog.DiscardHandler), nil); err == nil {
		t.Error("NewPruner accepted a retention shorter than the analytics window")
	}
}

func TestPrunerDeletesAuditEvents(t *testing.T) {
	store := &fakeStore{remaining: map[string]int{TableAuditEvents: 4}}
	p, metrics := newTestPruner(t, store, Config{AuditLog: DefaultAuditRetention})

	if err := p.prune(context.Background()); err != nil {
		t.Fatalf("prune() error = %v", err)
	}

	var found bool
	for _, call := range store.calls {
		if call.table == TableAuditEvents {
			found = true
			if want := fixedNow.Add(-DefaultAuditRetention); !call.cutoff.Equal(want) {
				t.Errorf("audit cutoff = %v, want %v", call.cutoff, want)
			}
		}
	}
	if !found || store.remaining[TableAuditEvents] != 0 {
		t.Errorf("calls = %+v, remaining = %v", store.calls, store.remaining)
	}
	if got := testutil.ToFloat64(metrics.deleted.WithLabelValues(TableAuditEvents)); got != 4 {
		t.Errorf("deleted audit events = %v, want 4", got)
	}
}

func TestConfigRejectsNegativeAuditRetention(t *testing.T) {
	if err := (Config{AuditLog: -time.Hour}).Validate(); err == nil {
		t.Error("negative audit log retention accepted")
	}
	if got := DefaultConfig().AuditLog; got != 365*24*time.Hour {
		t.Errorf("default audit log retention = %v", got)
	}
}
