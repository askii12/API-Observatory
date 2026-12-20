package domain

import (
	"context"
	"errors"
	"time"
)

// Alert rule limits and defaults (ADR-0004). The database enforces the same
// limits.
const (
	DefaultFailureThreshold  = 3
	DefaultRecoveryThreshold = 1
	MaxAlertThreshold        = 100
)

// IncidentKind is the rule that opened an incident (ADR-0009).
type IncidentKind string

const (
	// IncidentKindDown: FailureThreshold consecutive failed probes (ADR-0004).
	IncidentKindDown IncidentKind = "down"
	// IncidentKindSLOBurnFast and IncidentKindSLOBurnSlow: the SLO error
	// budget burns too fast (BurnLevels).
	IncidentKindSLOBurnFast IncidentKind = "slo_burn_fast"
	IncidentKindSLOBurnSlow IncidentKind = "slo_burn_slow"
	// IncidentKindLatencyAnomaly: latency far above its baseline (ADR-0010).
	IncidentKindLatencyAnomaly IncidentKind = "latency_anomaly"
	// IncidentKindTLSExpiry: the TLS certificate expires within the monitor's
	// TLSExpiryDays (ADR-0017).
	IncidentKindTLSExpiry IncidentKind = "tls_expiry"
)

// IncidentKinds lists every kind.
var IncidentKinds = []IncidentKind{IncidentKindDown, IncidentKindSLOBurnFast, IncidentKindSLOBurnSlow, IncidentKindLatencyAnomaly, IncidentKindTLSExpiry}

// Incident is a period during which a monitor broke one of its rules. A
// down incident opens after FailureThreshold consecutive failed probes and
// resolves after RecoveryThreshold consecutive successful ones; burn-rate
// incidents follow BurnLevels. A monitor has at most one open incident of
// each kind.
type Incident struct {
	ID         string       `json:"id"`
	MonitorID  string       `json:"monitor_id"`
	Kind       IncidentKind `json:"kind"`
	OpenedAt   time.Time    `json:"opened_at"`
	ResolvedAt *time.Time   `json:"resolved_at"`
	// FailureCount is, when the incident opened, the consecutive failures
	// (down) or the failed checks in the level's long window (burn rate).
	FailureCount int `json:"failure_count"`
	// LastError is the error of the latest failed probe while a down
	// incident was open, or the burn rate that opened a burn-rate incident.
	LastError *string `json:"last_error"`
	// Summary is the AI summary an admin asked for (ADR-0012), written by
	// SummaryModel at SummaryCreatedAt; all three are nil until then.
	Summary          *string    `json:"summary"`
	SummaryModel     *string    `json:"summary_model"`
	SummaryCreatedAt *time.Time `json:"summary_created_at"`
	// Acknowledgement and reminders (ADR-0023): who took the incident and
	// when, nil until then; the latest reminder and how many were sent.
	AcknowledgedAt *time.Time            `json:"acknowledged_at"`
	AcknowledgedBy *IncidentAcknowledger `json:"acknowledged_by"`
	RemindedAt     *time.Time            `json:"reminded_at"`
	ReminderCount  int                   `json:"reminder_count"`
}

// IncidentAcknowledger is the API key that acknowledged an incident, by ID
// and its name at the time.
type IncidentAcknowledger struct {
	KeyID string `json:"key_id"`
	Name  string `json:"name"`
}

// Reminder interval limits (ADR-0023): 0 turns reminders off. The database
// enforces the same.
const (
	MinReminderMinutes = 15
	MaxReminderMinutes = 1440
)

// ValidReminderMinutes reports whether minutes is 0 or within the limits.
func ValidReminderMinutes(minutes int) bool {
	return minutes == 0 || (minutes >= MinReminderMinutes && minutes <= MaxReminderMinutes)
}

// ErrIncidentResolved is returned when acknowledging an incident that has
// already resolved.
var ErrIncidentResolved = errors.New("incident is resolved")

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
	// Suppressed is set when the rule would have opened an incident but the
	// monitor was in maintenance (ADR-0016); Transition is then unchanged.
	Suppressed bool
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
	Kind      IncidentKind
	// Open selects open (true) or resolved (false) incidents; nil selects
	// both.
	Open   *bool
	Limit  int
	Offset int
}

// IncidentRepository reads incidents, newest first.
type IncidentRepository interface {
	List(ctx context.Context, filter IncidentFilter) ([]Incident, error)
	// Acknowledge records who took an open incident (ADR-0023) and returns
	// it; changed is false when it was already acknowledged. It returns
	// ErrNotFound for no such incident and ErrIncidentResolved for a
	// resolved one.
	Acknowledge(ctx context.Context, id string, by IncidentAcknowledger, at time.Time) (incident *Incident, changed bool, err error)
}
