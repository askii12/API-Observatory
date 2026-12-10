package domain

import (
	"context"
	"time"
)

// Alert rule limits and defaults (ADR-0004). The database enforces the same
// limits.
const (
	DefaultFailureThreshold  = 3
	DefaultRecoveryThreshold = 1
	MaxAlertThreshold        = 100
)

// Incident is a period during which a monitor kept failing: opened after
// FailureThreshold consecutive failed probes, resolved after
// RecoveryThreshold consecutive successful ones.
type Incident struct {
	ID         string     `json:"id"`
	MonitorID  string     `json:"monitor_id"`
	OpenedAt   time.Time  `json:"opened_at"`
	ResolvedAt *time.Time `json:"resolved_at"`
	// FailureCount is the number of consecutive failures when the incident
	// opened.
	FailureCount int `json:"failure_count"`
	// LastError is the error of the latest failed probe while the incident
	// was open.
	LastError *string `json:"last_error"`
}

// AlertRule is a monitor's alerting configuration.
type AlertRule struct {
	Enabled           bool
	FailureThreshold  int
	RecoveryThreshold int
}

// AlertCounters are a monitor's current streak; one of them is always 0.
type AlertCounters struct {
	ConsecutiveFailures  int
	ConsecutiveSuccesses int
}

// IncidentTransition is what a probe result does to a monitor's incident.
type IncidentTransition string

const (
	IncidentUnchanged IncidentTransition = ""
	IncidentOpened    IncidentTransition = "opened"
	IncidentResolved  IncidentTransition = "resolved"
)

// EvaluateProbe applies a probe result to the counters and decides whether
// it opens or resolves an incident.
//
// An incident opens only while alerts are enabled. It resolves after
// recovery even if alerts were disabled in the meantime, so a stale incident
// does not stay open.
func EvaluateProbe(
	rule AlertRule,
	counters AlertCounters,
	incidentOpen bool,
	status ProbeStatus,
) (AlertCounters, IncidentTransition) {
	if status == ProbeStatusSuccess {
		counters = AlertCounters{ConsecutiveSuccesses: counters.ConsecutiveSuccesses + 1}
		if incidentOpen && counters.ConsecutiveSuccesses >= rule.RecoveryThreshold {
			return counters, IncidentResolved
		}
		return counters, IncidentUnchanged
	}

	counters = AlertCounters{ConsecutiveFailures: counters.ConsecutiveFailures + 1}
	if rule.Enabled && !incidentOpen && counters.ConsecutiveFailures >= rule.FailureThreshold {
		return counters, IncidentOpened
	}
	return counters, IncidentUnchanged
}

// IncidentChange reports what recording a probe result did to the monitor's
// incident.
type IncidentChange struct {
	Transition IncidentTransition
	// IncidentID is set when Transition is not IncidentUnchanged.
	IncidentID string
	// Notifications is how many outbox rows the change queued: one per
	// enabled channel.
	Notifications int
}

// ProbeRecorder saves a probe result and applies it to the monitor's alert
// rule in one atomic step. It returns ErrNotFound if the monitor no longer
// exists.
type ProbeRecorder interface {
	Record(ctx context.Context, result ProbeResult) (IncidentChange, error)
}

// IncidentFilter selects incidents; empty fields match everything.
type IncidentFilter struct {
	MonitorID string
	// Open selects open (true) or resolved (false) incidents; nil selects
	// both.
	Open   *bool
	Limit  int
	Offset int
}

// IncidentRepository reads incidents, newest first.
type IncidentRepository interface {
	List(ctx context.Context, filter IncidentFilter) ([]Incident, error)
}
