package domain

import (
	"testing"
	"time"
)

func TestMaintenanceStateAt(t *testing.T) {
	start := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	w := MaintenanceWindow{StartsAt: start, EndsAt: start.Add(time.Hour)}
	for _, c := range []struct {
		at   time.Time
		want MaintenanceState
	}{
		{start.Add(-time.Nanosecond), MaintenanceUpcoming},
		{start, MaintenanceActive}, // the start is inside
		{start.Add(time.Hour - time.Nanosecond), MaintenanceActive},
		{start.Add(time.Hour), MaintenanceEnded}, // the end is not
	} {
		if got := w.StateAt(c.at); got != c.want {
			t.Errorf("StateAt(%v) = %s, want %s", c.at, got, c.want)
		}
	}
}

func TestMaintenanceNormalize(t *testing.T) {
	w := MaintenanceWindow{
		Title:      "  Upgrade\t",
		StartsAt:   time.Date(2026, 12, 14, 12, 0, 0, 0, time.FixedZone("CET", 3600)),
		MonitorIDs: []string{"B", "a", "b"},
	}
	w.Normalize()
	if w.Title != "Upgrade" || w.StartsAt.Location() != time.UTC || w.StartsAt.Hour() != 11 ||
		len(w.MonitorIDs) != 2 || w.MonitorIDs[0] != "b" || w.MonitorIDs[1] != "a" {
		t.Errorf("normalized = %+v", w)
	}
}
