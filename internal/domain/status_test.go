package domain

import (
	"testing"
	"time"
)

func TestBuildStatusPage(t *testing.T) {
	now := time.Date(2026, 12, 13, 15, 0, 0, 0, time.UTC)
	resolved := now.Add(-2 * time.Hour)
	monitors := []PublicMonitor{
		{ID: "b", Name: "Website", Enabled: true, Counts: map[string]DayCounts{
			"2026-12-13": {Checks: 100, Failures: 10},
			"2026-12-12": {Checks: 100},
			"2026-09-15": {Checks: 50}, // the oldest day shown
			"2026-09-14": {Checks: 50}, // one day too old
		}},
		{ID: "a", Name: "API", Enabled: true, Down: true},
		{ID: "c", Name: "Batch", Enabled: false, Down: true},
	}
	incidents := []PublicIncident{
		{MonitorID: "a", OpenedAt: now.Add(-time.Hour)},
		{MonitorID: "b", OpenedAt: now.Add(-3 * time.Hour), ResolvedAt: &resolved},
		{MonitorID: "gone", OpenedAt: now},
	}

	page := BuildStatusPage(monitors, incidents, nil, now)
	if page.Status != StatusPartialOutage || !page.UpdatedAt.Equal(now) {
		t.Errorf("status %s at %v", page.Status, page.UpdatedAt)
	}
	if len(page.Monitors) != 3 || page.Monitors[0].Name != "API" || page.Monitors[1].Name != "Batch" {
		t.Fatalf("monitors = %+v", page.Monitors)
	}
	api, batch, web := page.Monitors[0], page.Monitors[1], page.Monitors[2]
	if api.Status != MonitorStatusDown || batch.Status != MonitorStatusPaused || web.Status != MonitorStatusOperational {
		t.Errorf("states %s %s %s", api.Status, batch.Status, web.Status)
	}
	if api.Uptime != nil || len(api.Days) != StatusHistoryDays || api.Days[0].Availability != nil {
		t.Errorf("no checks: uptime %v, %d days", api.Uptime, len(api.Days))
	}
	if first, last := web.Days[0], web.Days[StatusHistoryDays-1]; first.Date != "2026-09-15" || first.Checks != 50 || last.Date != "2026-12-13" || *last.Availability != 0.9 {
		t.Errorf("days: first %+v, last %+v", first, last)
	}
	if *web.Uptime != 240.0/250 {
		t.Errorf("uptime = %v, want 0.96", *web.Uptime)
	}
	if len(page.Incidents) != 2 || page.Incidents[0].Monitor != "API" || page.Incidents[1].ResolvedAt == nil {
		t.Errorf("incidents = %+v", page.Incidents)
	}
}

func TestBuildStatusPageOverall(t *testing.T) {
	now := time.Now()
	for _, c := range []struct {
		name     string
		monitors []PublicMonitor
		want     string
	}{
		{"none", nil, StatusOperational},
		{"all up", []PublicMonitor{{ID: "a", Enabled: true}}, StatusOperational},
		{"all active down", []PublicMonitor{{ID: "a", Enabled: true, Down: true}, {ID: "b", Enabled: false}}, StatusMajorOutage},
		{"paused only", []PublicMonitor{{ID: "a", Enabled: false, Down: true}}, StatusOperational},
		// Monitors in maintenance do not count (ADR-0016).
		{"down and in maintenance", []PublicMonitor{{ID: "a", Enabled: true, Down: true, Maintenance: true}}, StatusOperational},
		{"others in maintenance", []PublicMonitor{{ID: "a", Enabled: true, Down: true}, {ID: "b", Enabled: true, Maintenance: true}}, StatusMajorOutage},
	} {
		if got := BuildStatusPage(c.monitors, nil, nil, now).Status; got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
	}
	if page := BuildStatusPage(nil, nil, nil, now); page.Monitors == nil || page.Incidents == nil || page.Maintenance == nil {
		t.Error("empty lists must not be null")
	}
}

func TestBuildStatusPageMaintenance(t *testing.T) {
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	monitors := []PublicMonitor{
		{ID: "a", Name: "API", Enabled: true, Down: true, Maintenance: true},
		{ID: "b", Name: "Batch", Enabled: false, Maintenance: true},
		{ID: "c", Name: "Checkout", Enabled: true},
	}
	maintenance := []PublicMaintenance{
		{Title: "Database upgrade", StartsAt: now.Add(-time.Hour), EndsAt: now.Add(time.Hour), MonitorIDs: []string{"c", "a", "private"}},
		{Title: "Gone private", StartsAt: now.Add(time.Hour), EndsAt: now.Add(2 * time.Hour), MonitorIDs: []string{"private"}},
	}

	page := BuildStatusPage(monitors, nil, maintenance, now)
	// Paused wins over maintenance, maintenance over down.
	if page.Monitors[0].Status != MonitorStatusMaintenance || page.Monitors[1].Status != MonitorStatusPaused ||
		page.Monitors[2].Status != MonitorStatusOperational {
		t.Errorf("states %s %s %s", page.Monitors[0].Status, page.Monitors[1].Status, page.Monitors[2].Status)
	}
	if page.Status != StatusOperational {
		t.Errorf("status = %s, want operational", page.Status)
	}
	// Only public monitors, by public name, sorted; a window left with none
	// is dropped.
	if len(page.Maintenance) != 1 || page.Maintenance[0].Title != "Database upgrade" ||
		len(page.Maintenance[0].Monitors) != 2 || page.Maintenance[0].Monitors[0] != "API" || page.Maintenance[0].Monitors[1] != "Checkout" {
		t.Errorf("maintenance = %+v", page.Maintenance)
	}
}
