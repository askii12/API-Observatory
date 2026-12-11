package domain

import (
	"strings"
	"testing"
	"time"
)

func TestAnomalyWindowFor(t *testing.T) {
	for interval, want := range map[time.Duration]time.Duration{
		30 * time.Second: 15 * time.Minute,
		time.Minute:      15 * time.Minute,
		5 * time.Minute:  25 * time.Minute,
		30 * time.Minute: time.Hour,
	} {
		if got := AnomalyWindowFor(interval); got != want {
			t.Errorf("AnomalyWindowFor(%s) = %s, want %s", interval, got, want)
		}
	}
}

func TestEvaluateAnomaly(t *testing.T) {
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	// Usual 120 ms, σ = 1.4826 × 10 ≈ 14.8 ms: opens at max(209, 180, 220) = 220 ms,
	// stays open down to max(164.5, 150, 170) = 170 ms.
	baseline := &LatencyBaseline{MedianMs: 120, MADMs: 10, SampleCount: 5000, ComputedAt: now.Add(-30 * time.Minute)}
	ms := func(v float64) *float64 { return &v }
	candidate := func(median float64, open bool) AnomalyCandidate {
		return AnomalyCandidate{
			MonitorID: "m1", Enabled: true, AlertsEnabled: true, IntervalSeconds: 60,
			Baseline: baseline, RecentMedianMs: ms(median), RecentCount: 15, Open: open,
		}
	}

	tests := []struct {
		name string
		c    AnomalyCandidate
		want IncidentTransition
	}{
		{"usual latency", candidate(130, false), IncidentUnchanged},
		{"just below opening", candidate(219, false), IncidentUnchanged},
		{"opens", candidate(220, false), IncidentOpened},
		{"stays open in the gap", candidate(171, true), IncidentUnchanged},
		{"resolves below the lower bound", candidate(169, true), IncidentResolved},
		{"too few recent checks", func() AnomalyCandidate { c := candidate(900, false); c.RecentCount = 4; return c }(), IncidentUnchanged},
		{"no baseline", func() AnomalyCandidate { c := candidate(900, false); c.Baseline = nil; return c }(), IncidentUnchanged},
		{"small baseline", func() AnomalyCandidate {
			c := candidate(900, false)
			c.Baseline = &LatencyBaseline{MedianMs: 120, MADMs: 10, SampleCount: 99, ComputedAt: now}
			return c
		}(), IncidentUnchanged},
		{"stale baseline", func() AnomalyCandidate {
			c := candidate(900, false)
			c.Baseline = &LatencyBaseline{MedianMs: 120, MADMs: 10, SampleCount: 5000, ComputedAt: now.Add(-4 * time.Hour)}
			return c
		}(), IncidentUnchanged},
		{"paused resolves", func() AnomalyCandidate { c := candidate(900, true); c.Enabled = false; return c }(), IncidentResolved},
		{"alerts off resolves", func() AnomalyCandidate { c := candidate(900, true); c.AlertsEnabled = false; return c }(), IncidentResolved},
		{"no recent checks resolves", func() AnomalyCandidate { c := candidate(0, true); c.RecentMedianMs = nil; c.RecentCount = 0; return c }(), IncidentResolved},
	}
	for _, tt := range tests {
		got := EvaluateAnomaly(tt.c, now)
		transition := IncidentUnchanged
		if got != nil {
			transition = got.Transition
			if got.Kind != IncidentKindLatencyAnomaly || got.MonitorID != "m1" {
				t.Errorf("%s: decision = %+v", tt.name, got)
			}
		}
		if transition != tt.want {
			t.Errorf("%s: transition %q, want %q", tt.name, transition, tt.want)
		}
	}

	opened := EvaluateAnomaly(candidate(850, false), now)
	if want := "median latency 850 ms over 15m, usual 120 ms (σ 15 ms)"; opened.Description != want || opened.FailureCount != 15 {
		t.Errorf("opened = %+v, want %q and 15 checks", opened, want)
	}
}

// A very stable endpoint (MAD 0) still needs a real slowdown.
func TestEvaluateAnomalyStableEndpoint(t *testing.T) {
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	c := AnomalyCandidate{
		Enabled: true, AlertsEnabled: true, IntervalSeconds: 60, RecentCount: 15,
		Baseline: &LatencyBaseline{MedianMs: 40, MADMs: 0, SampleCount: 5000, ComputedAt: now},
	}
	for median, opens := range map[float64]bool{45: false, 100: false, 139: false, 140: true} {
		c.RecentMedianMs = &median
		got := EvaluateAnomaly(c, now)
		if (got != nil) != opens {
			t.Errorf("median %v ms: decision %+v, want opens=%v", median, got, opens)
		}
		if got != nil && !strings.Contains(got.Description, "usual 40 ms (σ 0 ms)") {
			t.Errorf("description = %q", got.Description)
		}
	}
}
