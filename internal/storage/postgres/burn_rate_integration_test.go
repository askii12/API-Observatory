package postgres

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/askii12/api-observatory/internal/domain"
)

func insertCheck(t *testing.T, db *sql.DB, monitorID string, checkedAt time.Time, status domain.ProbeStatus) {
	t.Helper()
	if _, err := db.Exec(`
		INSERT INTO probe_results (monitor_id, status, status_code, latency_ms, checked_at)
		VALUES ($1, $2, 200, 10, $3)`, monitorID, string(status), checkedAt); err != nil {
		t.Fatal(err)
	}
}

func setSLO(t *testing.T, db *sql.DB, monitorID string, target any, interval int) {
	t.Helper()
	if _, err := db.Exec(`UPDATE monitors SET slo_target = $2, interval_seconds = $3 WHERE id = $1`, monitorID, target, interval); err != nil {
		t.Fatal(err)
	}
}

func candidateFor(t *testing.T, candidates []domain.BurnCandidate, monitorID string) *domain.BurnCandidate {
	t.Helper()
	for i := range candidates {
		if candidates[i].MonitorID == monitorID {
			return &candidates[i]
		}
	}
	return nil
}

func TestBurnRateListCandidates(t *testing.T) {
	db, repo := setupIntegrationDB(t)
	store := NewBurnRateStore(db)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)

	withSLO := createAlertingMonitor(t, repo, true, 3, 1)
	setSLO(t, db, withSLO.ID, 99.9, 60)
	rare := createAlertingMonitor(t, repo, true, 3, 1)
	setSLO(t, db, rare.ID, 99, 600) // short windows stretch to 30 min
	alertsOff := createAlertingMonitor(t, repo, false, 3, 1)
	setSLO(t, db, alertsOff.ID, 99.9, 60)
	noSLO := createAlertingMonitor(t, repo, true, 3, 1)
	lostSLO := createAlertingMonitor(t, repo, true, 3, 1) // has an open burn incident
	if _, err := db.Exec(`INSERT INTO incidents (monitor_id, kind, opened_at, failure_count) VALUES ($1, 'slo_burn_slow', $2, 3)`, lostSLO.ID, now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	// An open down incident does not make a monitor a candidate.
	if _, err := db.Exec(`INSERT INTO incidents (monitor_id, opened_at, failure_count) VALUES ($1, $2, 3)`, noSLO.ID, now); err != nil {
		t.Fatal(err)
	}

	for _, c := range []struct {
		age    time.Duration
		status domain.ProbeStatus
	}{
		{2 * time.Minute, domain.ProbeStatusFailure},  // all windows
		{10 * time.Minute, domain.ProbeStatusFailure}, // 1h, 6h, 30m
		{20 * time.Minute, domain.ProbeStatusSuccess}, // 1h, 6h, 30m
		{50 * time.Minute, domain.ProbeStatusFailure}, // 1h, 6h
		{3 * time.Hour, domain.ProbeStatusSuccess},    // 6h
		{7 * time.Hour, domain.ProbeStatusFailure},    // none
		{-time.Second, domain.ProbeStatusFailure},     // after now
	} {
		insertCheck(t, db, withSLO.ID, now.Add(-c.age), c.status)
		insertCheck(t, db, rare.ID, now.Add(-c.age), c.status)
	}

	candidates, err := store.ListCandidates(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(candidates) != 3 || candidateFor(t, candidates, alertsOff.ID) != nil || candidateFor(t, candidates, noSLO.ID) != nil {
		t.Fatalf("candidates = %+v, want the SLO, rare and lost-SLO monitors", candidates)
	}

	c := candidateFor(t, candidates, withSLO.ID)
	want := []domain.BurnCounts{
		{Long: domain.CheckCounts{Total: 4, Failed: 3}, Short: domain.CheckCounts{Total: 1, Failed: 1}},
		{Long: domain.CheckCounts{Total: 5, Failed: 3}, Short: domain.CheckCounts{Total: 3, Failed: 2}},
	}
	if c.SLOTarget == nil || *c.SLOTarget != 99.9 || !c.AlertsEnabled || c.IntervalSeconds != 60 || len(c.Open) != 0 {
		t.Errorf("candidate = %+v", c)
	}
	for i := range want {
		if c.Counts[i] != want[i] {
			t.Errorf("level %d counts = %+v, want %+v", i, c.Counts[i], want[i])
		}
	}

	r := candidateFor(t, candidates, rare.ID)
	if r.Counts[0].Short != (domain.CheckCounts{Total: 3, Failed: 2}) {
		t.Errorf("rare monitor's fast short window = %+v, want 30 minutes: 3 checks, 2 failed", r.Counts[0].Short)
	}

	l := candidateFor(t, candidates, lostSLO.ID)
	if l.SLOTarget != nil || !l.Open[domain.IncidentKindSLOBurnSlow] || l.Open[domain.IncidentKindSLOBurnFast] {
		t.Errorf("lost-SLO candidate = %+v, want no target and an open slow incident", l)
	}
}

func TestBurnRateApply(t *testing.T) {
	db, repo := setupIntegrationDB(t)
	store := NewBurnRateStore(db)
	channels := NewNotificationChannelRepository(db)
	ctx := context.Background()

	createTestChannel(t, channels, "ops", true)
	createTestChannel(t, channels, "off", false)
	monitor := createAlertingMonitor(t, repo, true, 3, 1)
	openedAt := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)

	open := domain.BurnDecision{
		MonitorID: monitor.ID, Kind: domain.IncidentKindSLOBurnFast, Transition: domain.IncidentOpened,
		FailureCount: 7, Description: "burn rate ×20.0 over 1h, ×30.0 over 5m (SLO 99.9%)",
	}
	change, err := store.Apply(ctx, open, openedAt)
	if err != nil || change.Transition != domain.IncidentOpened || change.IncidentID == "" || change.Notifications != 1 {
		t.Fatalf("open = %+v, %v", change, err)
	}

	// Opening again changes nothing: the incident is already open.
	if again, err := store.Apply(ctx, open, openedAt.Add(time.Minute)); err != nil || again.Transition != domain.IncidentUnchanged {
		t.Errorf("open again = %+v, %v", again, err)
	}

	// A down incident and the other burn level open alongside it.
	if _, err := db.Exec(`INSERT INTO incidents (monitor_id, opened_at, failure_count) VALUES ($1, $2, 3)`, monitor.ID, openedAt); err != nil {
		t.Fatalf("down incident beside a burn-rate one: %v", err)
	}
	slow := open
	slow.Kind = domain.IncidentKindSLOBurnSlow
	if c, err := store.Apply(ctx, slow, openedAt); err != nil || c.Transition != domain.IncidentOpened {
		t.Errorf("slow = %+v, %v", c, err)
	}

	incidents, err := NewIncidentRepository(db).List(ctx, domain.IncidentFilter{MonitorID: monitor.ID, Kind: domain.IncidentKindSLOBurnFast, Limit: 10})
	if err != nil || len(incidents) != 1 {
		t.Fatalf("fast incidents = %+v, %v", incidents, err)
	}
	if got := incidents[0]; got.ID != change.IncidentID || got.Kind != domain.IncidentKindSLOBurnFast || got.FailureCount != 7 ||
		got.LastError == nil || *got.LastError != open.Description || !got.OpenedAt.Equal(openedAt) {
		t.Errorf("incident = %+v", got)
	}

	resolve := domain.BurnDecision{MonitorID: monitor.ID, Kind: domain.IncidentKindSLOBurnFast, Transition: domain.IncidentResolved}
	resolved, err := store.Apply(ctx, resolve, openedAt.Add(20*time.Minute))
	if err != nil || resolved.Transition != domain.IncidentResolved || resolved.IncidentID != change.IncidentID {
		t.Fatalf("resolve = %+v, %v", resolved, err)
	}
	if again, err := store.Apply(ctx, resolve, openedAt.Add(21*time.Minute)); err != nil || again.Transition != domain.IncidentUnchanged {
		t.Errorf("resolve again = %+v, %v", again, err)
	}

	notifications := readNotifications(t, db, change.IncidentID)
	if len(notifications) != 2 || notifications[0].event != "opened" || notifications[1].event != "resolved" {
		t.Errorf("notifications = %+v, want opened and resolved to the enabled channel", notifications)
	}

	// The down incident and the slow one are still open.
	var openCount int
	if err := db.QueryRow(`SELECT COUNT(*) FROM incidents WHERE monitor_id = $1 AND resolved_at IS NULL`, monitor.ID).Scan(&openCount); err != nil || openCount != 2 {
		t.Errorf("open incidents = %d, %v; want 2", openCount, err)
	}

	// The database refuses a second open incident of one kind.
	if _, err := db.Exec(`INSERT INTO incidents (monitor_id, kind, opened_at, failure_count) VALUES ($1, 'slo_burn_slow', $2, 3)`, monitor.ID, openedAt); err == nil {
		t.Error("second open slo_burn_slow incident accepted")
	}

	// After resolving, the level can open a new incident.
	if reopened, err := store.Apply(ctx, open, openedAt.Add(time.Hour)); err != nil || reopened.Transition != domain.IncidentOpened || reopened.IncidentID == change.IncidentID {
		t.Errorf("reopen = %+v, %v; want a new incident", reopened, err)
	}
	if _, err := store.Apply(ctx, domain.BurnDecision{MonitorID: "00000000-0000-0000-0000-000000000000", Kind: domain.IncidentKindSLOBurnFast, Transition: domain.IncidentOpened, FailureCount: 3}, openedAt); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("unknown monitor: err = %v, want ErrNotFound", err)
	}
}

// A down incident is driven by probe results only: an open burn-rate
// incident neither blocks nor resolves it.
func TestRecordIgnoresBurnRateIncidents(t *testing.T) {
	db, repo := setupIntegrationDB(t)
	recorder := NewProbeResultRepository(db)
	ctx := context.Background()
	monitor := createAlertingMonitor(t, repo, true, 1, 1)
	start := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)

	if _, err := NewBurnRateStore(db).Apply(ctx, domain.BurnDecision{
		MonitorID: monitor.ID, Kind: domain.IncidentKindSLOBurnFast, Transition: domain.IncidentOpened, FailureCount: 3,
	}, start); err != nil {
		t.Fatal(err)
	}

	opened, err := recorder.Record(ctx, probeResult(monitor.ID, domain.ProbeStatusFailure, start.Add(time.Minute), "timeout"))
	if err != nil || opened.Transition != domain.IncidentOpened {
		t.Fatalf("failure = %+v, %v; want a down incident opened", opened, err)
	}
	resolved, err := recorder.Record(ctx, probeResult(monitor.ID, domain.ProbeStatusSuccess, start.Add(2*time.Minute), ""))
	if err != nil || resolved.Transition != domain.IncidentResolved || resolved.IncidentID != opened.IncidentID {
		t.Fatalf("success = %+v, %v; want the down incident resolved", resolved, err)
	}

	var burnOpen bool
	if err := db.QueryRow(`SELECT resolved_at IS NULL FROM incidents WHERE monitor_id = $1 AND kind = 'slo_burn_fast'`, monitor.ID).Scan(&burnOpen); err != nil || !burnOpen {
		t.Errorf("burn-rate incident open = %v, %v; want still open", burnOpen, err)
	}
}
