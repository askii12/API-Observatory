package postgres

import (
	"context"
	"testing"
	"time"

	"github.com/askii12/api-observatory/internal/domain"
)

func TestTLSExpiryStorage(t *testing.T) {
	db, monitors := setupIntegrationDB(t)
	results := NewProbeResultRepository(db)
	ctx := context.Background()

	monitor := createAlertingMonitor(t, monitors, true, 1, 1)
	if monitor.TLSExpiryDays != 0 {
		t.Fatalf("created with %d days", monitor.TLSExpiryDays)
	}
	monitor.TLSExpiryDays = 30
	if err := monitors.Update(ctx, monitor); err != nil {
		t.Fatal(err)
	}
	got, err := monitors.GetByID(ctx, monitor.ID)
	if err != nil || got.TLSExpiryDays != 30 {
		t.Fatalf("GetByID = %+v, %v", got, err)
	}
	monitor.TLSExpiryDays = 366
	if err := monitors.Update(ctx, monitor); err == nil {
		t.Error("366 days accepted by the database")
	}

	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	expires := time.Date(2027, 1, 2, 0, 0, 0, 0, time.UTC)
	withTLS := domain.ProbeResult{MonitorID: monitor.ID, Status: domain.ProbeStatusSuccess, LatencyMs: 10, CheckedAt: now, Location: "default", TLSExpiresAt: &expires}
	if _, err := results.Record(ctx, withTLS); err != nil {
		t.Fatal(err)
	}
	withoutTLS := withTLS
	withoutTLS.CheckedAt, withoutTLS.TLSExpiresAt = now.Add(-time.Minute), nil
	if _, err := results.Record(ctx, withoutTLS); err != nil {
		t.Fatal(err)
	}
	list, err := results.ListByMonitorID(ctx, monitor.ID, 10, 0)
	if err != nil || len(list) != 2 {
		t.Fatalf("list = %+v, %v", list, err)
	}
	if list[0].TLSExpiresAt == nil || !list[0].TLSExpiresAt.Equal(expires) || list[1].TLSExpiresAt != nil {
		t.Errorf("tls_expires_at = %v, %v", list[0].TLSExpiresAt, list[1].TLSExpiresAt)
	}
}

func TestListTLSCandidates(t *testing.T) {
	db, monitors := setupIntegrationDB(t)
	store := NewRuleStore(db)
	ctx := context.Background()
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	day := 24 * time.Hour

	create := func(enabled, alerts bool, days int) *domain.Monitor {
		t.Helper()
		m := createAlertingMonitor(t, monitors, alerts, 1, 1)
		m.Enabled, m.TLSExpiryDays = enabled, days
		if err := monitors.Update(ctx, m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	check := func(monitorID, location string, at time.Time, expires *time.Time) {
		t.Helper()
		if _, err := db.Exec(`
			INSERT INTO probe_results (monitor_id, status, status_code, latency_ms, checked_at, location, tls_expires_at)
			VALUES ($1, 'success', 200, 10, $2, $3, $4)`, monitorID, at, location, expires); err != nil {
			t.Fatal(err)
		}
	}
	at := func(d time.Duration) *time.Time { v := now.Add(d); return &v }

	multi := create(true, true, 14)
	// eu: the latest check counts, even if an older one saw an earlier expiry.
	check(multi.ID, "eu", now.Add(-2*time.Hour), at(2*day))
	check(multi.ID, "eu", now.Add(-time.Hour), at(60*day))
	// us: the earliest location wins; checks without TLS are skipped.
	check(multi.ID, "us", now.Add(-3*time.Hour), at(20*day))
	check(multi.ID, "us", now.Add(-time.Minute), nil)
	// Older than the lookback, and in the future: ignored.
	check(multi.ID, "ap", now.Add(-25*time.Hour), at(day))
	check(multi.ID, "ap", now.Add(time.Minute), at(day))

	stale := create(true, true, 14)
	check(stale.ID, "eu", now.Add(-25*time.Hour), at(day))

	off := create(true, true, 0)
	paused := create(false, true, 14)
	silent := create(true, false, 14)

	// A paused monitor with an open incident is still listed, to resolve it.
	pausedOpen := create(false, true, 14)
	if _, err := store.Apply(ctx, domain.RuleDecision{
		MonitorID: pausedOpen.ID, Kind: domain.IncidentKindTLSExpiry, Transition: domain.IncidentOpened,
		FailureCount: 1, Description: "certificate expires soon",
	}, now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}

	candidates, err := store.ListTLSCandidates(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]domain.TLSCandidate{}
	for _, c := range candidates {
		byID[c.MonitorID] = c
	}
	for _, m := range []*domain.Monitor{off, paused, silent} {
		if _, ok := byID[m.ID]; ok {
			t.Errorf("monitor %s listed", m.ID)
		}
	}
	if c := byID[multi.ID]; c.ExpiresAt == nil || !c.ExpiresAt.Equal(*at(20 * day)) || c.Open || c.ExpiryDays != 14 {
		t.Errorf("multi = %+v", c)
	}
	if c, ok := byID[stale.ID]; !ok || c.ExpiresAt != nil {
		t.Errorf("stale = %+v, %v", c, ok)
	}
	if c, ok := byID[pausedOpen.ID]; !ok || !c.Open || c.Enabled {
		t.Errorf("paused open = %+v, %v", c, ok)
	}
	if decision := domain.EvaluateTLSExpiry(byID[pausedOpen.ID], now); decision == nil || decision.Transition != domain.IncidentResolved {
		t.Errorf("paused open decision = %+v", decision)
	}
}
