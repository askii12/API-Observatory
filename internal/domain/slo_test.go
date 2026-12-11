package domain

import (
	"math"
	"testing"
	"time"
)

func TestValidSLOTarget(t *testing.T) {
	for _, target := range []float64{50, 90, 99, 99.5, 99.9, 99.95, 99.999} {
		if !ValidSLOTarget(target) {
			t.Errorf("ValidSLOTarget(%v) = false, want true", target)
		}
	}
	for _, target := range []float64{49.999, 100, 99.9999, 12.3456, -1, math.NaN(), math.Inf(1)} {
		if ValidSLOTarget(target) {
			t.Errorf("ValidSLOTarget(%v) = true, want false", target)
		}
	}
}

func near(t *testing.T, name string, got *float64, want float64) {
	t.Helper()
	if got == nil || math.Abs(*got-want) > 1e-9 {
		t.Errorf("%s = %v, want %v", name, deref(got), want)
	}
}

func deref(v *float64) any {
	if v == nil {
		return nil
	}
	return *v
}

func TestNewSLOReport(t *testing.T) {
	end := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	start := end.Add(-SLOWindow)
	from := start.Add(time.Hour)

	// 99% target over 10,000 checks allows 100 failures; 40 used.
	report := NewSLOReport("m1", 99, start, end, SLOCounts{
		Window:   CheckCounts{Total: 10_000, Failed: 40},
		Periods:  []CheckCounts{{Total: 20, Failed: 4}, {Total: 120, Failed: 6}, {}, {Total: 1000, Failed: 10}},
		DataFrom: &from,
	})

	if report.Window != "672h0m0s" || report.TotalChecks != 10_000 || report.FailedChecks != 40 || report.DataFrom != &from {
		t.Errorf("report = %+v", report)
	}
	near(t, "availability", report.Availability, 99.6)
	if math.Abs(report.ErrorBudget.AllowedFailures-100) > 1e-9 || math.Abs(report.ErrorBudget.RemainingFailures-60) > 1e-9 {
		t.Errorf("budget = %+v, want 100 allowed, 60 remaining", report.ErrorBudget)
	}
	near(t, "remaining ratio", report.ErrorBudget.RemainingRatio, 0.6)

	if len(report.BurnRates) != 4 || report.BurnRates[0].Period != "1h0m0s" || report.BurnRates[3].Period != "72h0m0s" {
		t.Fatalf("burn rates = %+v", report.BurnRates)
	}
	near(t, "1h burn", report.BurnRates[0].Rate, 20) // 20% failing against 1% allowed
	near(t, "6h burn", report.BurnRates[1].Rate, 5)  // 5%
	near(t, "72h burn", report.BurnRates[3].Rate, 1) // exactly on budget
	if report.BurnRates[2].Rate != nil {
		t.Errorf("24h burn without checks = %v, want nil", *report.BurnRates[2].Rate)
	}
}

func TestNewSLOReportOverspentAndEmpty(t *testing.T) {
	end := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	start := end.Add(-SLOWindow)

	overspent := NewSLOReport("m1", 99.9, start, end, SLOCounts{Window: CheckCounts{Total: 1000, Failed: 3}})
	near(t, "remaining ratio", overspent.ErrorBudget.RemainingRatio, -2)
	if math.Abs(overspent.ErrorBudget.RemainingFailures-(-2)) > 1e-9 {
		t.Errorf("remaining failures = %v, want -2", overspent.ErrorBudget.RemainingFailures)
	}

	empty := NewSLOReport("m1", 99.9, start, end, SLOCounts{})
	if empty.Availability != nil || empty.ErrorBudget.RemainingRatio != nil || empty.ErrorBudget.AllowedFailures != 0 {
		t.Errorf("empty report = %+v, want no availability or ratio", empty)
	}
	for _, rate := range empty.BurnRates {
		if rate.Rate != nil {
			t.Errorf("burn rate %s = %v, want nil", rate.Period, *rate.Rate)
		}
	}
}
