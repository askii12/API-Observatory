package domain

import (
	"testing"
	"time"
)

func TestEvaluateTLSExpiry(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	at := func(d time.Duration) *time.Time { v := now.Add(d); return &v }
	day := 24 * time.Hour
	base := TLSCandidate{MonitorID: "m", Enabled: true, AlertsEnabled: true, ExpiryDays: 14}

	for _, c := range []struct {
		name string
		mod  func(*TLSCandidate)
		want IncidentTransition
	}{
		{"far away", func(c *TLSCandidate) { c.ExpiresAt = at(30 * day) }, IncidentUnchanged},
		{"exactly at the threshold opens", func(c *TLSCandidate) { c.ExpiresAt = at(14 * day) }, IncidentOpened},
		{"within the threshold", func(c *TLSCandidate) { c.ExpiresAt = at(9 * day) }, IncidentOpened},
		{"already open stays", func(c *TLSCandidate) { c.ExpiresAt = at(9 * day); c.Open = true }, IncidentUnchanged},
		{"renewed resolves", func(c *TLSCandidate) { c.ExpiresAt = at(90 * day); c.Open = true }, IncidentResolved},
		{"no data keeps it open", func(c *TLSCandidate) { c.Open = true }, IncidentUnchanged},
		{"no data opens nothing", func(c *TLSCandidate) {}, IncidentUnchanged},
		{"threshold 0 resolves", func(c *TLSCandidate) { c.ExpiresAt = at(day); c.ExpiryDays = 0; c.Open = true }, IncidentResolved},
		{"threshold 0 opens nothing", func(c *TLSCandidate) { c.ExpiresAt = at(day); c.ExpiryDays = 0 }, IncidentUnchanged},
		{"paused resolves", func(c *TLSCandidate) { c.ExpiresAt = at(day); c.Enabled = false; c.Open = true }, IncidentResolved},
		{"alerts off resolves", func(c *TLSCandidate) { c.ExpiresAt = at(day); c.AlertsEnabled = false; c.Open = true }, IncidentResolved},
	} {
		candidate := base
		c.mod(&candidate)
		got := IncidentUnchanged
		decision := EvaluateTLSExpiry(candidate, now)
		if decision != nil {
			got = decision.Transition
			if decision.Kind != IncidentKindTLSExpiry || decision.MonitorID != "m" {
				t.Errorf("%s: decision = %+v", c.name, decision)
			}
		}
		if got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}

	opened := EvaluateTLSExpiry(TLSCandidate{MonitorID: "m", Enabled: true, AlertsEnabled: true, ExpiryDays: 14, ExpiresAt: at(9*day + time.Hour)}, now)
	if opened.FailureCount != 1 || opened.Description != "certificate expires 2026-12-29 (in 9 days)" {
		t.Errorf("opened = %+v", opened)
	}
}

func TestDescribeTLSExpiry(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	for d, want := range map[time.Duration]string{
		36 * time.Hour: "certificate expires 2026-12-22 (in 1 day)",
		time.Hour:      "certificate expires 2026-12-20 (in less than a day)",
		-time.Hour:     "certificate expired 2026-12-20",
	} {
		if got := DescribeTLSExpiry(now.Add(d), now); got != want {
			t.Errorf("DescribeTLSExpiry(%v) = %q, want %q", d, got, want)
		}
	}
}
