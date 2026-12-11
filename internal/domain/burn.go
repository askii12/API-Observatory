package domain

import (
	"fmt"
	"strconv"
	"time"
)

// BurnLevel is one burn-rate alert level (ADR-0009): it fires when both its
// long and its short window burn the error budget at Rate or faster.
type BurnLevel struct {
	Kind        IncidentKind
	LongWindow  time.Duration
	ShortWindow time.Duration
	Rate        float64
}

// BurnLevels are the multiwindow, multi-burn-rate levels of the Google SRE
// Workbook for a 28-day SLO window: fast spends 2% of the budget in an hour,
// slow 5% in six hours.
var BurnLevels = []BurnLevel{
	{Kind: IncidentKindSLOBurnFast, LongWindow: time.Hour, ShortWindow: 5 * time.Minute, Rate: 14.4},
	{Kind: IncidentKindSLOBurnSlow, LongWindow: 6 * time.Hour, ShortWindow: 30 * time.Minute, Rate: 6},
}

// MaxBurnWindow is the longest window BurnLevels look at.
const MaxBurnWindow = 6 * time.Hour

// MinBurnFailures is how many failed checks a level's long window needs
// before it fires: one failed check of a rarely checked monitor is not an
// alert.
const MinBurnFailures = 3

// ShortWindowFor stretches the short window to at least three checks of a
// monitor checked every interval, capped at the long window.
func (l BurnLevel) ShortWindowFor(interval time.Duration) time.Duration {
	return min(max(l.ShortWindow, 3*interval), l.LongWindow)
}

// BurnCounts are a monitor's checks in one level's long and short window.
type BurnCounts struct {
	Long  CheckCounts
	Short CheckCounts
}

// burnRate is a window's failure ratio divided by the one target allows;
// ok is false without checks.
func burnRate(target float64, c CheckCounts) (rate float64, ok bool) {
	if c.Total == 0 {
		return 0, false
	}
	return float64(c.Failed) / float64(c.Total) / ((100 - target) / 100), true
}

// Fires reports whether the level fires for a monitor with the given target.
func (l BurnLevel) Fires(target float64, c BurnCounts) bool {
	if c.Long.Failed < MinBurnFailures {
		return false
	}
	long, okLong := burnRate(target, c.Long)
	short, okShort := burnRate(target, c.Short)
	// The tolerance keeps a burn of exactly Rate from missing it by a
	// rounding error: 18 of 125 at 99% is 14.399999...
	const tolerance = 1e-9
	return okLong && okShort && long >= l.Rate-tolerance && short >= l.Rate-tolerance
}

// BurnCandidate is a monitor the burn-rate loop looks at: one with an SLO
// and alerts, or one with an open burn-rate incident.
type BurnCandidate struct {
	MonitorID       string
	SLOTarget       *float64
	AlertsEnabled   bool
	IntervalSeconds int
	// Counts are per level, in BurnLevels order.
	Counts []BurnCounts
	// Open holds the kinds of the monitor's open burn-rate incidents.
	Open map[IncidentKind]bool
}

// RuleDecision is a change the rule loop makes to one incident: a burn rate
// (ADR-0009) or a latency anomaly (ADR-0010).
type RuleDecision struct {
	MonitorID  string
	Kind       IncidentKind
	Transition IncidentTransition
	// FailureCount and Description are set when opening.
	FailureCount int
	Description  string
}

// EvaluateBurn decides which of a monitor's burn-rate incidents open or
// resolve. A level that does not fire resolves its open incident; that
// includes a monitor that lost its SLO or alerts, or has no recent checks.
func EvaluateBurn(c BurnCandidate) []RuleDecision {
	var decisions []RuleDecision
	for i, level := range BurnLevels {
		var counts BurnCounts
		if i < len(c.Counts) {
			counts = c.Counts[i]
		}
		fires := c.SLOTarget != nil && c.AlertsEnabled && level.Fires(*c.SLOTarget, counts)
		open := c.Open[level.Kind]

		switch {
		case fires && !open:
			decisions = append(decisions, RuleDecision{
				MonitorID:    c.MonitorID,
				Kind:         level.Kind,
				Transition:   IncidentOpened,
				FailureCount: int(counts.Long.Failed),
				Description:  describeBurn(level, *c.SLOTarget, counts, time.Duration(c.IntervalSeconds)*time.Second),
			})
		case !fires && open:
			decisions = append(decisions, RuleDecision{MonitorID: c.MonitorID, Kind: level.Kind, Transition: IncidentResolved})
		}
	}
	return decisions
}

func describeBurn(level BurnLevel, target float64, c BurnCounts, interval time.Duration) string {
	long, _ := burnRate(target, c.Long)
	short, _ := burnRate(target, c.Short)
	return fmt.Sprintf("burn rate ×%.1f over %s, ×%.1f over %s (SLO %s%%)",
		long, shortDuration(level.LongWindow),
		short, shortDuration(level.ShortWindowFor(interval)),
		strconv.FormatFloat(target, 'f', -1, 64))
}

// shortDuration prints 1h0m0s as 1h and 30m0s as 30m.
func shortDuration(d time.Duration) string {
	s := d.String()
	for _, suffix := range []string{"m0s", "h0m"} {
		if len(s) > len(suffix) && s[len(s)-len(suffix):] == suffix {
			s = s[:len(s)-len(suffix)+1]
		}
	}
	return s
}
