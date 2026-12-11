package postgres

import (
	"context"
	"database/sql"
	"math"
	"testing"
	"time"

	"github.com/askii12/api-observatory/internal/domain"
)

func insertLatency(t *testing.T, db *sql.DB, monitorID string, checkedAt time.Time, status domain.ProbeStatus, latencyMs int) {
	t.Helper()
	if _, err := db.Exec(`
		INSERT INTO probe_results (monitor_id, status, status_code, latency_ms, checked_at)
		VALUES ($1, $2, 200, $3, $4)`, monitorID, string(status), latencyMs, checkedAt); err != nil {
		t.Fatal(err)
	}
}

func readBaseline(t *testing.T, db *sql.DB, monitorID string) *domain.LatencyBaseline {
	t.Helper()
	var b domain.LatencyBaseline
	err := db.QueryRow(`SELECT median_ms, mad_ms, sample_count, computed_at FROM latency_baselines WHERE monitor_id = $1`, monitorID).
		Scan(&b.MedianMs, &b.MADMs, &b.SampleCount, &b.ComputedAt)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return &b
}

func TestRefreshLatencyBaselines(t *testing.T) {
	db, repo := setupIntegrationDB(t)
	store := NewRuleStore(db)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)

	if _, ok, err := store.BaselinesComputedAt(ctx); err != nil || ok {
		t.Fatalf("no baselines yet: ok %v, %v", ok, err)
	}

	monitor := createAlertingMonitor(t, repo, true, 3, 1)
	few := createAlertingMonitor(t, repo, true, 3, 1)
	alertsOff := createAlertingMonitor(t, repo, false, 3, 1)

	// 120 checks an hour apart going back 5 days: latencies 100..119 repeating,
	// so median 109.5 and MAD 5. Failures, checks in the last hour and checks
	// older than 7 days do not count.
	for i := range 120 {
		at := now.Add(-time.Duration(i+2) * time.Hour)
		insertLatency(t, db, monitor.ID, at, domain.ProbeStatusSuccess, 100+i%20)
		insertLatency(t, db, alertsOff.ID, at, domain.ProbeStatusSuccess, 100)
	}
	insertLatency(t, db, monitor.ID, now.Add(-3*time.Hour), domain.ProbeStatusFailure, 30000)
	insertLatency(t, db, monitor.ID, now.Add(-10*time.Minute), domain.ProbeStatusSuccess, 9000)
	insertLatency(t, db, monitor.ID, now.Add(-8*24*time.Hour), domain.ProbeStatusSuccess, 9000)
	for i := range 99 {
		insertLatency(t, db, few.ID, now.Add(-time.Duration(i+2)*time.Hour), domain.ProbeStatusSuccess, 100)
	}

	stored, err := store.RefreshLatencyBaselines(ctx, now)
	if err != nil || stored != 1 {
		t.Fatalf("stored = %d, %v; want 1", stored, err)
	}
	b := readBaseline(t, db, monitor.ID)
	if b == nil || math.Abs(b.MedianMs-109.5) > 1e-9 || math.Abs(b.MADMs-5) > 1e-9 || b.SampleCount != 120 || !b.ComputedAt.Equal(now) {
		t.Errorf("baseline = %+v, want median 109.5, MAD 5, 120 samples", b)
	}
	if readBaseline(t, db, few.ID) != nil || readBaseline(t, db, alertsOff.ID) != nil {
		t.Error("baselines stored for a monitor with 99 checks or alerts off")
	}
	if at, ok, err := store.BaselinesComputedAt(ctx); err != nil || !ok || !at.Equal(now) {
		t.Errorf("computed at %s, %v, %v; want %s", at, ok, err, now)
	}

	// A monitor that stops qualifying loses its baseline at the next refresh.
	if _, err := db.Exec(`UPDATE monitors SET alerts_enabled = false WHERE id = $1`, monitor.ID); err != nil {
		t.Fatal(err)
	}
	if stored, err := store.RefreshLatencyBaselines(ctx, now.Add(time.Hour)); err != nil || stored != 0 || readBaseline(t, db, monitor.ID) != nil {
		t.Errorf("after alerts off: stored %d, %v, baseline %+v", stored, err, readBaseline(t, db, monitor.ID))
	}
}

func TestListAnomalyCandidates(t *testing.T) {
	db, repo := setupIntegrationDB(t)
	store := NewRuleStore(db)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)

	monitor := createAlertingMonitor(t, repo, true, 3, 1)
	rare := createAlertingMonitor(t, repo, true, 3, 1)
	if _, err := db.Exec(`UPDATE monitors SET interval_seconds = 600 WHERE id = $1`, rare.ID); err != nil {
		t.Fatal(err)
	}
	noBaseline := createAlertingMonitor(t, repo, true, 3, 1)
	pausedOpen := createAlertingMonitor(t, repo, true, 3, 1)
	if _, err := db.Exec(`UPDATE monitors SET enabled = false WHERE id = $1`, pausedOpen.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO incidents (monitor_id, kind, opened_at, failure_count) VALUES ($1, 'latency_anomaly', $2, 5)`, pausedOpen.ID, now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{monitor.ID, rare.ID} {
		if _, err := db.Exec(`INSERT INTO latency_baselines (monitor_id, median_ms, mad_ms, sample_count, computed_at) VALUES ($1, 120, 10, 5000, $2)`, id, now); err != nil {
			t.Fatal(err)
		}
	}

	// Recent checks: 14 minutes ago up to now; 40 minutes ago only the
	// rare monitor's 50-minute window sees.
	for _, c := range []struct {
		age     time.Duration
		status  domain.ProbeStatus
		latency int
	}{
		{time.Minute, domain.ProbeStatusSuccess, 800},
		{5 * time.Minute, domain.ProbeStatusSuccess, 900},
		{14 * time.Minute, domain.ProbeStatusSuccess, 700},
		{6 * time.Minute, domain.ProbeStatusFailure, 30000}, // failures do not count
		{40 * time.Minute, domain.ProbeStatusSuccess, 100},
		{-time.Second, domain.ProbeStatusSuccess, 5000}, // after now
	} {
		insertLatency(t, db, monitor.ID, now.Add(-c.age), c.status, c.latency)
		insertLatency(t, db, rare.ID, now.Add(-c.age), c.status, c.latency)
	}

	candidates, err := store.ListAnomalyCandidates(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]domain.AnomalyCandidate{}
	for _, c := range candidates {
		byID[c.MonitorID] = c
	}
	if len(candidates) != 3 {
		t.Fatalf("candidates = %+v, want monitor, rare and paused-with-incident", candidates)
	}
	if _, ok := byID[noBaseline.ID]; ok {
		t.Error("monitor without a baseline listed")
	}

	m := byID[monitor.ID]
	if m.RecentCount != 3 || m.RecentMedianMs == nil || *m.RecentMedianMs != 800 || m.Baseline == nil || m.Baseline.MedianMs != 120 || m.Open || !m.Enabled {
		t.Errorf("monitor = %+v, want 3 recent checks with median 800", m)
	}
	r := byID[rare.ID]
	if r.RecentCount != 4 || r.RecentMedianMs == nil || *r.RecentMedianMs != 750 {
		t.Errorf("rare = %+v, want its 50-minute window: 4 checks, median 750", r)
	}
	p := byID[pausedOpen.ID]
	if !p.Open || p.Enabled || p.Baseline != nil || p.RecentMedianMs != nil || p.RecentCount != 0 {
		t.Errorf("paused = %+v, want open, no baseline, no recent checks", p)
	}
}
