package postgres

import (
	"context"
	"testing"
	"time"

	"github.com/askii12/api-observatory/internal/domain"
)

func TestMonitorSLOTargetPersists(t *testing.T) {
	db, repo := setupIntegrationDB(t)
	ctx := context.Background()

	monitor := createTestMonitor(t, repo)
	if monitor.SLOTarget != nil {
		t.Fatalf("default slo_target = %v, want nil", *monitor.SLOTarget)
	}

	target := 99.95
	monitor.SLOTarget = &target
	if err := repo.Update(ctx, monitor); err != nil {
		t.Fatal(err)
	}
	got, err := repo.GetByID(ctx, monitor.ID)
	if err != nil || got.SLOTarget == nil || *got.SLOTarget != 99.95 {
		t.Fatalf("GetByID slo_target = %v, %v; want exactly 99.95", got.SLOTarget, err)
	}

	// NUMERIC keeps the decimal exact.
	var stored string
	if err := db.QueryRow(`SELECT slo_target::text FROM monitors WHERE id = $1`, monitor.ID).Scan(&stored); err != nil || stored != "99.950" {
		t.Errorf("stored = %q, %v; want 99.950", stored, err)
	}

	// The claim query returns it too.
	claimed, err := newTestScheduler(t, db).ClaimDue(ctx, "w1", 10, time.Minute)
	if err != nil || len(claimed) != 1 || claimed[0].SLOTarget == nil || *claimed[0].SLOTarget != 99.95 {
		t.Errorf("ClaimDue = %+v, %v", claimed, err)
	}

	monitor.SLOTarget = nil
	if err := repo.Update(ctx, monitor); err != nil {
		t.Fatal(err)
	}
	if got, _ := repo.GetByID(ctx, monitor.ID); got.SLOTarget != nil {
		t.Errorf("cleared slo_target = %v, want nil", *got.SLOTarget)
	}

	// The database refuses targets outside the limits, whatever the API does.
	if _, err := db.Exec(`UPDATE monitors SET slo_target = 100 WHERE id = $1`, monitor.ID); err == nil {
		t.Error("slo_target 100 accepted by the database")
	}
}

func TestSLOCountChecks(t *testing.T) {
	db, repo := setupIntegrationDB(t)
	ctx := context.Background()
	monitor := createTestMonitor(t, repo)
	other := createTestMonitor(t, repo)

	end := time.Now().UTC().Truncate(time.Second)
	start := end.Add(-domain.SLOWindow)

	insert := func(monitorID string, age time.Duration, status string) {
		t.Helper()
		if _, err := db.Exec(`
			INSERT INTO probe_results (monitor_id, status, status_code, latency_ms, checked_at)
			VALUES ($1, $2, 200, 100, $3)`, monitorID, status, end.Add(-age)); err != nil {
			t.Fatal(err)
		}
	}

	insert(monitor.ID, 30*time.Minute, "failure")  // in every period
	insert(monitor.ID, 2*time.Hour, "success")     // 6h and longer
	insert(monitor.ID, 5*time.Hour, "failure")     // 6h and longer
	insert(monitor.ID, 30*time.Hour, "success")    // 72h only
	insert(monitor.ID, 10*24*time.Hour, "failure") // window only
	insert(monitor.ID, 27*24*time.Hour, "success") // oldest in the window
	insert(monitor.ID, 29*24*time.Hour, "failure") // before the window
	insert(monitor.ID, -time.Minute, "failure")    // after the end
	insert(other.ID, time.Minute, "failure")       // another monitor

	counts, err := NewSLORepository(db).CountChecks(ctx, monitor.ID, start, end)
	if err != nil {
		t.Fatal(err)
	}

	if counts.Window != (domain.CheckCounts{Total: 6, Failed: 3}) {
		t.Errorf("window = %+v, want 6 checks, 3 failed", counts.Window)
	}
	want := []domain.CheckCounts{{Total: 1, Failed: 1}, {Total: 3, Failed: 2}, {Total: 3, Failed: 2}, {Total: 4, Failed: 2}}
	for i, period := range domain.BurnRatePeriods {
		if counts.Periods[i] != want[i] {
			t.Errorf("%s = %+v, want %+v", period, counts.Periods[i], want[i])
		}
	}
	if counts.DataFrom == nil || !counts.DataFrom.Equal(end.Add(-27*24*time.Hour)) {
		t.Errorf("data_from = %v, want the 27-day-old check", counts.DataFrom)
	}

	empty, err := NewSLORepository(db).CountChecks(ctx, createTestMonitor(t, repo).ID, start, end)
	if err != nil || empty.Window.Total != 0 || empty.DataFrom != nil {
		t.Errorf("no checks: %+v, %v", empty, err)
	}
}
