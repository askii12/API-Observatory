package domain

import "time"

type ProbeStatus string

const (
	ProbeStatusSuccess ProbeStatus = "success"
	ProbeStatusFailure ProbeStatus = "failure"
)

type ProbeResult struct {
	ID           string      `json:"id"`
	MonitorID    string      `json:"monitor_id"`
	Status       ProbeStatus `json:"status"`
	StatusCode   *int        `json:"status_code,omitempty"`
	LatencyMs    int64       `json:"latency_ms"`
	ErrorMessage *string     `json:"error_message,omitempty"`
	CheckedAt    time.Time   `json:"checked_at"`
	// Location is where the check ran (ADR-0011).
	Location string `json:"location"`
	// Maintenance is set when the check ran in a maintenance window of its
	// monitor (ADR-0016); such checks count neither for nor against
	// availability and the SLO.
	Maintenance bool `json:"maintenance"`
}
