package domain

import (
	"fmt"
	"time"
)

// Latency anomalies (ADR-0010): the median latency of a monitor's recent
// successful checks against a robust baseline of the past week.
const (
	// The baseline covers successful checks from BaselineWindow ago up to
	// BaselineGap ago; the gap keeps an anomaly in progress out of it.
	BaselineWindow = 7 * 24 * time.Hour
	BaselineGap    = time.Hour
	// MinBaselineSamples is how many checks a baseline needs.
	MinBaselineSamples = 100
	// BaselineRefreshInterval is how often baselines are recomputed;
	// MaxBaselineAge is how old one may get before it is not used.
	BaselineRefreshInterval = time.Hour
	MaxBaselineAge          = 3 * time.Hour

	// The recent window: AnomalyWindow, stretched to AnomalyWindowChecks
	// intervals, at most MaxAnomalyWindow; it needs MinAnomalySamples
	// successful checks.
	AnomalyWindow       = 15 * time.Minute
	AnomalyWindowChecks = 5
	MaxAnomalyWindow    = time.Hour
	MinAnomalySamples   = 5
)

// madToSigma turns a median absolute deviation into an estimate of the
// standard deviation (exact for normal data).
const madToSigma = 1.4826

// anomalyBounds are the three conditions of an anomaly: the recent median
// is at least Sigmas σ, Ratio times and Ms milliseconds above the baseline.
type anomalyBounds struct {
	Sigmas, Ratio, Ms float64
}

var (
	anomalyOpens    = anomalyBounds{Sigmas: 6, Ratio: 1.5, Ms: 100}
	anomalyContinue = anomalyBounds{Sigmas: 3, Ratio: 1.25, Ms: 50}
)

// AnomalyWindowFor is the recent window of a monitor checked every interval.
func AnomalyWindowFor(interval time.Duration) time.Duration {
	return min(max(AnomalyWindow, AnomalyWindowChecks*interval), MaxAnomalyWindow)
}

// LatencyBaseline is a monitor's usual latency: the median and the median
// absolute deviation of its successful checks.
type LatencyBaseline struct {
	MedianMs    float64
	MADMs       float64
	SampleCount int64
	ComputedAt  time.Time
}

// Sigma estimates the standard deviation, ignoring outliers.
func (b LatencyBaseline) Sigma() float64 { return madToSigma * b.MADMs }

func (b LatencyBaseline) exceeded(medianMs float64, bounds anomalyBounds) bool {
	return medianMs >= b.MedianMs+bounds.Sigmas*b.Sigma() &&
		medianMs >= bounds.Ratio*b.MedianMs &&
		medianMs >= b.MedianMs+bounds.Ms
}

// AnomalyCandidate is a monitor the rule loop checks for a latency anomaly:
// one with alerts and a baseline, or one with an open anomaly incident.
type AnomalyCandidate struct {
	MonitorID       string
	Enabled         bool
	AlertsEnabled   bool
	IntervalSeconds int
	Baseline        *LatencyBaseline
	// RecentMedianMs is the median latency of the successful checks in the
	// recent window, nil without any; RecentCount is how many there were.
	RecentMedianMs *float64
	RecentCount    int64
	Open           bool
}

// EvaluateAnomaly decides whether a monitor's latency anomaly opens or
// resolves at now; nil when nothing changes. An open anomaly resolves when
// the median falls below the lower bounds, or when nothing can be measured:
// the monitor is paused or lost its alerts or baseline.
func EvaluateAnomaly(c AnomalyCandidate, now time.Time) *RuleDecision {
	measurable := c.Enabled && c.AlertsEnabled && c.Baseline != nil &&
		c.Baseline.SampleCount >= MinBaselineSamples &&
		now.Sub(c.Baseline.ComputedAt) <= MaxBaselineAge &&
		c.RecentMedianMs != nil && c.RecentCount >= MinAnomalySamples

	bounds := anomalyOpens
	if c.Open {
		bounds = anomalyContinue
	}
	anomalous := measurable && c.Baseline.exceeded(*c.RecentMedianMs, bounds)

	switch {
	case anomalous && !c.Open:
		window := AnomalyWindowFor(time.Duration(c.IntervalSeconds) * time.Second)
		return &RuleDecision{
			MonitorID:    c.MonitorID,
			Kind:         IncidentKindLatencyAnomaly,
			Transition:   IncidentOpened,
			FailureCount: int(c.RecentCount),
			Description: fmt.Sprintf("median latency %.0f ms over %s, usual %.0f ms (σ %.0f ms)",
				*c.RecentMedianMs, shortDuration(window), c.Baseline.MedianMs, c.Baseline.Sigma()),
		}
	case !anomalous && c.Open:
		return &RuleDecision{MonitorID: c.MonitorID, Kind: IncidentKindLatencyAnomaly, Transition: IncidentResolved}
	}
	return nil
}
