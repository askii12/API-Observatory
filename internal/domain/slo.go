package domain

import (
	"context"
	"errors"
	"math"
	"time"
)

// Availability SLOs (ADR-0008): a monitor's target is the percentage of
// checks that should succeed over a rolling window.
const (
	MinSLOTarget = 50.0
	MaxSLOTarget = 99.999

	// SLOWindow is four whole weeks, so every weekday counts equally.
	SLOWindow = 28 * 24 * time.Hour
)

// BurnRatePeriods are the recent periods whose burn rate is reported.
var BurnRatePeriods = []time.Duration{time.Hour, 6 * time.Hour, 24 * time.Hour, 72 * time.Hour}

// ErrNoSLO is returned for the SLO of a monitor that has no target.
var ErrNoSLO = errors.New("monitor has no SLO")

// ValidSLOTarget reports whether target is within the limits and has at most
// three decimals, which the NUMERIC(6,3) column stores exactly.
func ValidSLOTarget(target float64) bool {
	if math.IsNaN(target) || target < MinSLOTarget || target > MaxSLOTarget {
		return false
	}
	scaled := target * 1000
	return math.Abs(scaled-math.Round(scaled)) < 1e-6
}

// CheckCounts are the checks of one period and how many of them failed.
type CheckCounts struct {
	Total  int64
	Failed int64
}

// SLOCounts are what the SLO is computed from: the checks of the whole
// window, of each burn-rate period (in BurnRatePeriods order), and the
// oldest check counted.
type SLOCounts struct {
	Window   CheckCounts
	Periods  []CheckCounts
	DataFrom *time.Time
}

// SLORepository counts a monitor's checks for its SLO.
type SLORepository interface {
	CountChecks(ctx context.Context, monitorID string, windowStart, windowEnd time.Time) (*SLOCounts, error)
}

type ErrorBudget struct {
	// AllowedFailures is how many of the window's checks may fail:
	// total × (1 − target).
	AllowedFailures   float64 `json:"allowed_failures"`
	RemainingFailures float64 `json:"remaining_failures"`
	// RemainingRatio is 1 when untouched, 0 when spent and negative when
	// overspent; nil without checks.
	RemainingRatio *float64 `json:"remaining_ratio"`
}

type BurnRate struct {
	Period       string `json:"period"`
	TotalChecks  int64  `json:"total_checks"`
	FailedChecks int64  `json:"failed_checks"`
	// Rate is the period's failure ratio divided by the allowed one: 1
	// spends the budget exactly over the window. Nil without checks.
	Rate *float64 `json:"burn_rate"`
}

type SLOReport struct {
	MonitorID    string      `json:"monitor_id"`
	Target       float64     `json:"target"`
	Window       string      `json:"window"`
	WindowStart  time.Time   `json:"window_start"`
	WindowEnd    time.Time   `json:"window_end"`
	DataFrom     *time.Time  `json:"data_from"`
	TotalChecks  int64       `json:"total_checks"`
	FailedChecks int64       `json:"failed_checks"`
	Availability *float64    `json:"availability"`
	ErrorBudget  ErrorBudget `json:"error_budget"`
	BurnRates    []BurnRate  `json:"burn_rates"`
}

// NewSLOReport computes the SLO of a monitor with the given target from its
// check counts.
func NewSLOReport(monitorID string, target float64, windowStart, windowEnd time.Time, counts SLOCounts) SLOReport {
	allowedRatio := (100 - target) / 100

	report := SLOReport{
		MonitorID:    monitorID,
		Target:       target,
		Window:       windowEnd.Sub(windowStart).String(),
		WindowStart:  windowStart,
		WindowEnd:    windowEnd,
		DataFrom:     counts.DataFrom,
		TotalChecks:  counts.Window.Total,
		FailedChecks: counts.Window.Failed,
		BurnRates:    make([]BurnRate, 0, len(BurnRatePeriods)),
	}

	allowed := float64(counts.Window.Total) * allowedRatio
	report.ErrorBudget = ErrorBudget{
		AllowedFailures:   allowed,
		RemainingFailures: allowed - float64(counts.Window.Failed),
	}
	if counts.Window.Total > 0 {
		availability := float64(counts.Window.Total-counts.Window.Failed) * 100 / float64(counts.Window.Total)
		report.Availability = &availability
		remaining := 1 - float64(counts.Window.Failed)/allowed
		report.ErrorBudget.RemainingRatio = &remaining
	}

	for i, period := range BurnRatePeriods {
		var c CheckCounts
		if i < len(counts.Periods) {
			c = counts.Periods[i]
		}
		rate := BurnRate{Period: period.String(), TotalChecks: c.Total, FailedChecks: c.Failed}
		if c.Total > 0 {
			value := float64(c.Failed) / float64(c.Total) / allowedRatio
			rate.Rate = &value
		}
		report.BurnRates = append(report.BurnRates, rate)
	}
	return report
}
