package postgres

import (
	"context"
	"testing"
	"time"

	"github.com/askii12/api-observatory/internal/domain"
)

func TestStatusPageStorage(t *testing.T) {
	db, repo := setupIntegrationDB(t)
	ctx := context.Background()
	now := time.Now().UTC()
	today := utcDay(now)

	// Public fields round-trip through create, get and update.
	public := createAlertingMonitor(t, repo, true, 3, 1)
	name := "Payments"
	public.Public, public.PublicName = true, &name
	if err := repo.Update(ctx, public); err != nil {
		t.Fatal(err)
	}
	got, err := repo.GetByID(ctx, public.ID)
	if err != nil || !got.Public || got.PublicName == nil || *got.PublicName != "Payments" {
		t.Fatalf("public monitor = %+v, %v", got, err)
	}
	private := createAlertingMonitor(t, repo, true, 3, 1)
	if private.Public || private.PublicName != nil {
		t.Fatalf("new monitor is public: %+v", private)
	}

	insert := func(monitorID string, at time.Time, status domain.ProbeStatus) {
		t.Helper()
		if _, err := db.Exec(`INSERT INTO probe_results (monitor_id, status, latency_ms, checked_at) VALUES ($1, $2, 10, $3)`,
			monitorID, string(status), at); err != nil {
			t.Fatal(err)
		}
	}
	yesterday := today.Add(-12 * time.Hour)
	for _, id := range []string{public.ID, private.ID} {
		insert(id, yesterday, domain.ProbeStatusSuccess)
		insert(id, yesterday.Add(time.Minute), domain.ProbeStatusFailure)
		insert(id, today.Add(time.Second), domain.ProbeStatusSuccess)
		insert(id, today.AddDate(0, 0, -3), domain.ProbeStatusSuccess) // not refreshed
	}

	rules := NewRuleStore(db)
	for range 2 { // idempotent
		if stored, err := rules.RefreshDailyChecks(ctx, now); err != nil || stored != 4 {
			t.Fatalf("refresh: %d rows, %v; want 4", stored, err)
		}
	}
	// An old day, as if kept from before the probe result retention.
	if _, err := db.Exec(`INSERT INTO monitor_daily_checks VALUES ($1, $2, 100, 1), ($1, $3, 5, 0)`,
		public.ID, today.AddDate(0, 0, -60), today.AddDate(0, 0, -200)); err != nil {
		t.Fatal(err)
	}

	from := today.AddDate(0, 0, -(domain.StatusHistoryDays - 1))
	monitors, err := NewStatusRepository(db).PublicMonitors(ctx, from, now)
	if err != nil || len(monitors) != 1 {
		t.Fatalf("public monitors = %+v, %v", monitors, err)
	}
	m := monitors[0]
	date := func(d time.Time) string { return d.Format(domain.DateLayout) }
	if m.Name != "Payments" || !m.Enabled || m.Down || len(m.Counts) != 3 ||
		m.Counts[date(yesterday)] != (domain.DayCounts{Checks: 2, Failures: 1}) ||
		m.Counts[date(today)] != (domain.DayCounts{Checks: 1}) ||
		m.Counts[date(today.AddDate(0, 0, -60))] != (domain.DayCounts{Checks: 100, Failures: 1}) {
		t.Errorf("public monitor = %+v", m)
	}

	// Incidents: only down ones of public monitors, open or recently resolved.
	old, recent := now.Add(-20*24*time.Hour), now.Add(-time.Hour)
	if _, err := db.Exec(`
		INSERT INTO incidents (monitor_id, kind, opened_at, resolved_at, failure_count) VALUES
			($1, 'down', $3, NULL, 3),
			($1, 'down', $4, $4, 3),
			($1, 'down', $5, $5, 3),
			($1, 'latency_anomaly', $3, NULL, 15),
			($2, 'down', $3, NULL, 3)`,
		public.ID, private.ID, now, recent, old); err != nil {
		t.Fatal(err)
	}
	incidents, err := NewStatusRepository(db).PublicIncidents(ctx, now.Add(-domain.StatusIncidentWindow))
	if err != nil || len(incidents) != 2 || incidents[0].ResolvedAt != nil || incidents[1].ResolvedAt == nil {
		t.Errorf("incidents = %+v, %v", incidents, err)
	}
	if monitors, _ := NewStatusRepository(db).PublicMonitors(ctx, from, now); len(monitors) != 1 || !monitors[0].Down {
		t.Errorf("open down incident not reported: %+v", monitors)
	}

	// Pruning keeps 90 days.
	deleted, err := NewRetentionStore(db).DeleteDailyChecksBefore(ctx, now.Add(-domain.DailyChecksExpiry), 100)
	if err != nil || deleted != 1 {
		t.Errorf("pruned %d, %v; want the 200-day-old row", deleted, err)
	}
}
