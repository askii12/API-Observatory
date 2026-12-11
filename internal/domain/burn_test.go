package domain

import (
	"testing"
	"time"
)

func TestShortWindowFor(t *testing.T) {
	fast, slow := BurnLevels[0], BurnLevels[1]
	tests := []struct {
		level    BurnLevel
		interval time.Duration
		want     time.Duration
	}{
		{fast, 30 * time.Second, 5 * time.Minute},
		{fast, time.Minute, 5 * time.Minute},
		{fast, 10 * time.Minute, 30 * time.Minute},
		{fast, time.Hour, time.Hour}, // capped at the long window
		{slow, time.Minute, 30 * time.Minute},
		{slow, 15 * time.Minute, 45 * time.Minute},
		{slow, 24 * time.Hour, 6 * time.Hour},
	}
	for _, tt := range tests {
		if got := tt.level.ShortWindowFor(tt.interval); got != tt.want {
			t.Errorf("%s with interval %s: %s, want %s", tt.level.Kind, tt.interval, got, tt.want)
		}
	}
}

func TestBurnLevelFires(t *testing.T) {
	fast := BurnLevels[0] // ×14.4
	// Target 99%: 1% may fail, so ×14.4 is 14.4% failing.
	tests := []struct {
		name   string
		counts BurnCounts
		want   bool
	}{
		{"both windows at the rate", BurnCounts{Long: CheckCounts{100, 15}, Short: CheckCounts{5, 1}}, true},
		{"exactly the rate", BurnCounts{Long: CheckCounts{125, 18}, Short: CheckCounts{125, 18}}, true},
		{"short window recovered", BurnCounts{Long: CheckCounts{60, 30}, Short: CheckCounts{5, 0}}, false},
		{"long window below", BurnCounts{Long: CheckCounts{100, 10}, Short: CheckCounts{5, 5}}, false},
		{"too few failures", BurnCounts{Long: CheckCounts{2, 2}, Short: CheckCounts{2, 2}}, false},
		{"no checks in the short window", BurnCounts{Long: CheckCounts{60, 30}}, false},
		{"no checks", BurnCounts{}, false},
	}
	for _, tt := range tests {
		if got := fast.Fires(99, tt.counts); got != tt.want {
			t.Errorf("%s: Fires = %v, want %v", tt.name, got, tt.want)
		}
	}
}

func TestEvaluateBurn(t *testing.T) {
	target := 99.9
	burning := BurnCounts{Long: CheckCounts{60, 6}, Short: CheckCounts{5, 1}} // ×100 and ×200
	calm := BurnCounts{Long: CheckCounts{360, 0}, Short: CheckCounts{30, 0}}

	t.Run("opens a firing level", func(t *testing.T) {
		got := EvaluateBurn(BurnCandidate{
			MonitorID: "m1", SLOTarget: &target, AlertsEnabled: true, IntervalSeconds: 60,
			Counts: []BurnCounts{burning, calm},
		})
		if len(got) != 1 {
			t.Fatalf("decisions = %+v, want one", got)
		}
		d := got[0]
		if d.Kind != IncidentKindSLOBurnFast || d.Transition != IncidentOpened || d.FailureCount != 6 || d.MonitorID != "m1" {
			t.Errorf("decision = %+v", d)
		}
		if want := "burn rate ×100.0 over 1h, ×200.0 over 5m (SLO 99.9%)"; d.Description != want {
			t.Errorf("description = %q, want %q", d.Description, want)
		}
	})

	t.Run("keeps an open incident that still fires", func(t *testing.T) {
		got := EvaluateBurn(BurnCandidate{
			SLOTarget: &target, AlertsEnabled: true, IntervalSeconds: 60,
			Counts: []BurnCounts{burning, burning},
			Open:   map[IncidentKind]bool{IncidentKindSLOBurnFast: true, IncidentKindSLOBurnSlow: true},
		})
		if len(got) != 0 {
			t.Errorf("decisions = %+v, want none", got)
		}
	})

	for name, c := range map[string]BurnCandidate{
		"recovered":   {SLOTarget: &target, AlertsEnabled: true, Counts: []BurnCounts{calm, calm}},
		"SLO removed": {AlertsEnabled: true, Counts: []BurnCounts{burning, burning}},
		"alerts off":  {SLOTarget: &target, Counts: []BurnCounts{burning, burning}},
		"no checks":   {SLOTarget: &target, AlertsEnabled: true},
	} {
		t.Run("resolves when "+name, func(t *testing.T) {
			c.Open = map[IncidentKind]bool{IncidentKindSLOBurnFast: true, IncidentKindSLOBurnSlow: true}
			got := EvaluateBurn(c)
			if len(got) != 2 || got[0].Transition != IncidentResolved || got[1].Transition != IncidentResolved ||
				got[0].Kind != IncidentKindSLOBurnFast || got[1].Kind != IncidentKindSLOBurnSlow {
				t.Errorf("decisions = %+v, want both resolved", got)
			}
		})
	}
}

func TestShortDuration(t *testing.T) {
	for d, want := range map[time.Duration]string{
		time.Hour: "1h", 6 * time.Hour: "6h", 5 * time.Minute: "5m", 90 * time.Minute: "1h30m", 45 * time.Second: "45s",
	} {
		if got := shortDuration(d); got != want {
			t.Errorf("shortDuration(%s) = %q, want %q", d, got, want)
		}
	}
}
