package postgres

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/askii12/api-observatory/internal/domain"
)

func createWindow(t *testing.T, repo *MaintenanceRepository, starts, ends time.Time, monitorIDs ...string) *domain.MaintenanceWindow {
	t.Helper()
	window := &domain.MaintenanceWindow{Title: "Upgrade", StartsAt: starts, EndsAt: ends, MonitorIDs: monitorIDs}
	if err := repo.Create(context.Background(), window); err != nil {
		t.Fatalf("create maintenance window: %v", err)
	}
	return window
}

func insertMaintenanceCheck(t *testing.T, db *sql.DB, monitorID string, checkedAt time.Time, status domain.ProbeStatus) {
	t.Helper()
	if _, err := db.Exec(`
		INSERT INTO probe_results (monitor_id, status, status_code, latency_ms, checked_at, maintenance)
		VALUES ($1, $2, 200, 10, $3, TRUE)`, monitorID, string(status), checkedAt); err != nil {
		t.Fatal(err)
	}
}

func TestMaintenanceRepository(t *testing.T) {
	db, monitors := setupIntegrationDB(t)
	repo := NewMaintenanceRepository(db)
	ctx := context.Background()

	a := createAlertingMonitor(t, monitors, true, 1, 1)
	b := createAlertingMonitor(t, monitors, true, 1, 1)
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)

	active := createWindow(t, repo, now.Add(-time.Hour), now.Add(time.Hour), a.ID, b.ID)
	if active.ID == "" || len(active.MonitorIDs) != 2 || active.CreatedAt.IsZero() {
		t.Fatalf("created = %+v", active)
	}
	upcoming := createWindow(t, repo, now.Add(time.Hour), now.Add(2*time.Hour), b.ID)
	ended := createWindow(t, repo, now.Add(-3*time.Hour), now.Add(-2*time.Hour), a.ID)

	list := func(filter domain.MaintenanceFilter) []string {
		t.Helper()
		filter.Now, filter.Limit = now, 10
		windows, err := repo.List(ctx, filter)
		if err != nil {
			t.Fatalf("List(%+v) error = %v", filter, err)
		}
		ids := make([]string, len(windows))
		for i, w := range windows {
			ids[i] = w.ID
		}
		return ids
	}
	// Latest start first.
	if got := list(domain.MaintenanceFilter{}); len(got) != 3 || got[0] != upcoming.ID || got[2] != ended.ID {
		t.Errorf("all = %v", got)
	}
	for state, want := range map[domain.MaintenanceState]string{
		domain.MaintenanceActive: active.ID, domain.MaintenanceUpcoming: upcoming.ID, domain.MaintenanceEnded: ended.ID,
	} {
		if got := list(domain.MaintenanceFilter{State: state}); len(got) != 1 || got[0] != want {
			t.Errorf("%s = %v", state, got)
		}
	}
	if got := list(domain.MaintenanceFilter{MonitorID: a.ID}); len(got) != 2 || got[0] != active.ID {
		t.Errorf("monitor a = %v", got)
	}

	// Update replaces the monitors.
	active.Title, active.MonitorIDs = "Shorter", []string{a.ID}
	if err := repo.Update(ctx, active); err != nil || active.Title != "Shorter" || len(active.MonitorIDs) != 1 {
		t.Fatalf("update = %+v, %v", active, err)
	}
	if got := list(domain.MaintenanceFilter{MonitorID: b.ID}); len(got) != 1 || got[0] != upcoming.ID {
		t.Errorf("monitor b after update = %v", got)
	}

	// An unknown monitor stores nothing.
	missing := &domain.MaintenanceWindow{Title: "x", StartsAt: now, EndsAt: now.Add(time.Hour),
		MonitorIDs: []string{a.ID, "00000000-0000-4000-8000-000000000000"}}
	if err := repo.Create(ctx, missing); !errors.Is(err, domain.ErrUnknownMonitor) {
		t.Errorf("create with unknown monitor: %v", err)
	}
	active.MonitorIDs = []string{"00000000-0000-4000-8000-000000000000"}
	if err := repo.Update(ctx, active); !errors.Is(err, domain.ErrUnknownMonitor) {
		t.Errorf("update with unknown monitor: %v", err)
	}
	if got, err := repo.GetByID(ctx, active.ID); err != nil || got.Title != "Shorter" || len(got.MonitorIDs) != 1 || got.MonitorIDs[0] != a.ID {
		t.Errorf("after failed update = %+v, %v", got, err)
	}
	if got := list(domain.MaintenanceFilter{}); len(got) != 3 {
		t.Errorf("windows after failed create = %v", got)
	}

	// The database bounds the length too.
	if _, err := db.Exec(`INSERT INTO maintenance_windows (title, starts_at, ends_at) VALUES ('x', $1, $2)`,
		now, now.Add(domain.MaxMaintenanceDuration+time.Second)); err == nil {
		t.Error("a window longer than 7 days was stored")
	}

	// Deleting a monitor takes it out of its windows.
	if err := monitors.Delete(ctx, b.ID); err != nil {
		t.Fatal(err)
	}
	if got, err := repo.GetByID(ctx, upcoming.ID); err != nil || len(got.MonitorIDs) != 0 {
		t.Errorf("after monitor delete = %+v, %v", got, err)
	}

	if err := repo.Delete(ctx, ended.ID); err != nil {
		t.Fatal(err)
	}
	for _, err := range []error{repo.Delete(ctx, ended.ID), func() error { _, err := repo.GetByID(ctx, "nope"); return err }()} {
		if !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("err = %v, want not found", err)
		}
	}
	active.ID = ended.ID
	if err := repo.Update(ctx, active); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("update deleted: %v", err)
	}
}

func TestRecordInMaintenance(t *testing.T) {
	db, monitors := setupIntegrationDB(t)
	results := NewProbeResultRepository(db)
	ctx := context.Background()

	monitor := createAlertingMonitor(t, monitors, true, 2, 1)
	start := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	at := func(minute int) time.Time { return start.Add(time.Duration(minute) * time.Minute) }
	createWindow(t, NewMaintenanceRepository(db), at(0), at(3), monitor.ID)

	// Failures in the window: the threshold of 2 is reached at minute 1, but
	// nothing opens.
	for minute, wantSuppressed := range []bool{false, true, true} {
		change, err := results.Record(ctx, probeResult(monitor.ID, domain.ProbeStatusFailure, at(minute), "down for upgrade"))
		if err != nil || change.Transition != domain.IncidentUnchanged || change.Suppressed != wantSuppressed {
			t.Fatalf("minute %d: %+v, %v", minute, change, err)
		}
	}
	if got := readIncidents(t, db, monitor.ID); len(got) != 0 {
		t.Fatalf("incidents in the window = %+v", got)
	}

	// The end is outside the window: still down, the incident opens at once.
	change, err := results.Record(ctx, probeResult(monitor.ID, domain.ProbeStatusFailure, at(3), "still down"))
	if err != nil || change.Transition != domain.IncidentOpened || change.Suppressed {
		t.Fatalf("after the window: %+v, %v", change, err)
	}
	if got := readIncidents(t, db, monitor.ID); len(got) != 1 || got[0].failureCount != 4 || !got[0].openedAt.Equal(at(3)) {
		t.Errorf("incident = %+v", got)
	}

	var marked, total int
	if err := db.QueryRow(`SELECT COUNT(*) FILTER (WHERE maintenance), COUNT(*) FROM probe_results WHERE monitor_id = $1`,
		monitor.ID).Scan(&marked, &total); err != nil || marked != 3 || total != 4 {
		t.Errorf("marked %d of %d, %v", marked, total, err)
	}
	listed, err := results.ListByMonitorID(ctx, monitor.ID, 10, 0)
	if err != nil || len(listed) != 4 || listed[0].Maintenance || !listed[1].Maintenance {
		t.Errorf("listed = %+v, %v", listed, err)
	}

	// An incident open when a window starts resolves as usual.
	createWindow(t, NewMaintenanceRepository(db), at(4), at(10), monitor.ID)
	change, err = results.Record(ctx, probeResult(monitor.ID, domain.ProbeStatusSuccess, at(5), ""))
	if err != nil || change.Transition != domain.IncidentResolved {
		t.Errorf("recovery in a window: %+v, %v", change, err)
	}
}

func TestApplyInMaintenance(t *testing.T) {
	db, monitors := setupIntegrationDB(t)
	store := NewRuleStore(db)
	ctx := context.Background()

	monitor := createAlertingMonitor(t, monitors, true, 3, 1)
	start := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	createWindow(t, NewMaintenanceRepository(db), start, start.Add(time.Hour), monitor.ID)

	open := domain.RuleDecision{MonitorID: monitor.ID, Kind: domain.IncidentKindLatencyAnomaly, Transition: domain.IncidentOpened, FailureCount: 1}
	change, err := store.Apply(ctx, open, start.Add(30*time.Minute))
	if err != nil || !change.Suppressed || change.Transition != domain.IncidentUnchanged {
		t.Fatalf("in the window: %+v, %v", change, err)
	}
	if got := readIncidents(t, db, monitor.ID); len(got) != 0 {
		t.Fatalf("incidents = %+v", got)
	}

	change, err = store.Apply(ctx, open, start.Add(time.Hour))
	if err != nil || change.Suppressed || change.Transition != domain.IncidentOpened {
		t.Errorf("after the window: %+v, %v", change, err)
	}
}

func TestMaintenanceChecksAreNotCounted(t *testing.T) {
	db, monitors := setupIntegrationDB(t)
	ctx := context.Background()

	monitor := createAlertingMonitor(t, monitors, true, 3, 1)
	now := time.Now().UTC().Truncate(time.Second)
	insertCheck(t, db, monitor.ID, now.Add(-3*time.Minute), domain.ProbeStatusSuccess)
	insertCheck(t, db, monitor.ID, now.Add(-2*time.Minute), domain.ProbeStatusFailure)
	insertMaintenanceCheck(t, db, monitor.ID, now.Add(-90*time.Second), domain.ProbeStatusFailure)
	insertMaintenanceCheck(t, db, monitor.ID, now.Add(-time.Minute), domain.ProbeStatusFailure)

	counts, err := NewSLORepository(db).CountChecks(ctx, monitor.ID, now.Add(-time.Hour), now)
	if err != nil || counts.Window.Total != 2 || counts.Window.Failed != 1 {
		t.Errorf("SLO counts = %+v, %v", counts, err)
	}

	analytics := NewAnalyticsRepository(db)
	metrics, err := analytics.GetMonitorMetrics(ctx, monitor.ID, now.Add(-time.Hour), now)
	if err != nil || metrics.TotalChecks != 2 || metrics.FailedChecks != 1 {
		t.Errorf("metrics = %+v, %v", metrics, err)
	}
	buckets, err := analytics.GetAvailabilityTimeline(ctx, monitor.ID, now.Add(-time.Hour), now, time.Hour)
	if err != nil || len(buckets) != 1 || buckets[0].TotalChecks != 2 {
		t.Errorf("availability = %+v, %v", buckets, err)
	}

	setSLO(t, db, monitor.ID, 99.9, 60)
	burn, err := NewRuleStore(db).ListBurnCandidates(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	if c := candidateFor(t, burn, monitor.ID); c.Counts[0].Long.Total != 2 {
		t.Errorf("burn counts = %+v", c.Counts)
	}

	if _, err := db.Exec(`UPDATE monitors SET public = TRUE WHERE id = $1`, monitor.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := NewRuleStore(db).RefreshDailyChecks(ctx, now); err != nil {
		t.Fatal(err)
	}
	var checks, failures int
	if err := db.QueryRow(`SELECT COALESCE(SUM(checks), 0), COALESCE(SUM(failures), 0) FROM monitor_daily_checks WHERE monitor_id = $1`,
		monitor.ID).Scan(&checks, &failures); err != nil || checks != 2 || failures != 1 {
		t.Errorf("daily checks %d/%d, %v", checks, failures, err)
	}
	public, err := NewStatusRepository(db).PublicMonitors(ctx, now.AddDate(0, 0, -1), now)
	if err != nil || len(public) != 1 || public[0].Counts[utcDay(now).Format(domain.DateLayout)].Checks != 2 {
		t.Errorf("public monitors = %+v, %v", public, err)
	}
}

func TestStatusMaintenance(t *testing.T) {
	db, monitors := setupIntegrationDB(t)
	repo := NewMaintenanceRepository(db)
	status := NewStatusRepository(db)
	ctx := context.Background()

	public := createAlertingMonitor(t, monitors, true, 3, 1)
	private := createAlertingMonitor(t, monitors, true, 3, 1)
	if _, err := db.Exec(`UPDATE monitors SET public = TRUE WHERE id = $1`, public.ID); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)

	active := createWindow(t, repo, now.Add(-time.Hour), now.Add(time.Hour), public.ID, private.ID)
	soon := createWindow(t, repo, now.Add(24*time.Hour), now.Add(25*time.Hour), public.ID)
	createWindow(t, repo, now.Add(8*24*time.Hour), now.Add(8*24*time.Hour+time.Hour), public.ID) // beyond the horizon
	createWindow(t, repo, now.Add(-time.Hour), now.Add(time.Hour), private.ID)                   // no public monitor
	createWindow(t, repo, now.Add(-2*time.Hour), now.Add(-time.Hour), public.ID)                 // ended

	windows, err := status.PublicMaintenance(ctx, now, now.Add(domain.StatusMaintenanceHorizon))
	if err != nil || len(windows) != 2 {
		t.Fatalf("public maintenance = %+v, %v", windows, err)
	}
	if !windows[0].StartsAt.Equal(active.StartsAt) || len(windows[0].MonitorIDs) != 1 || windows[0].MonitorIDs[0] != public.ID ||
		!windows[1].StartsAt.Equal(soon.StartsAt) {
		t.Errorf("public maintenance = %+v", windows)
	}

	listed, err := status.PublicMonitors(ctx, now.AddDate(0, 0, -1), now)
	if err != nil || len(listed) != 1 || !listed[0].Maintenance {
		t.Errorf("public monitors = %+v, %v", listed, err)
	}
	listed, err = status.PublicMonitors(ctx, now.AddDate(0, 0, -1), now.Add(2*time.Hour))
	if err != nil || len(listed) != 1 || listed[0].Maintenance {
		t.Errorf("public monitors after the window = %+v, %v", listed, err)
	}

	// Retention deletes windows that ended before the cutoff.
	deleted, err := NewRetentionStore(db).DeleteMaintenanceEndedBefore(ctx, now.Add(-30*time.Minute), 100)
	if err != nil || deleted != 1 {
		t.Errorf("deleted %d, %v", deleted, err)
	}
}
