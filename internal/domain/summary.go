package domain

import (
	"context"
	"errors"
	"time"
)

// AI incident summaries (ADR-0012).

// SummaryLeadTime is how long before an incident opened its checks are
// included, to show what changed.
const SummaryLeadTime = 30 * time.Minute

// MaxSummaryErrors is how many distinct error messages a summary is given.
const MaxSummaryErrors = 10

var (
	// ErrSummariesDisabled: no summarizer is configured.
	ErrSummariesDisabled = errors.New("AI summaries are not configured")
	// ErrSummaryRefused: the model declined to write the summary.
	ErrSummaryRefused = errors.New("summary refused")
)

// SummaryInput is everything a summary is written from: aggregates over
// the incident's checks, never the monitor URL.
type SummaryInput struct {
	MonitorName       string
	IntervalSeconds   int
	AlertsEnabled     bool
	FailureThreshold  int
	RecoveryThreshold int
	SLOTarget         *float64

	Incident Incident
	// Now ends the window of an open incident.
	Now time.Time

	// Before covers SummaryLeadTime before the incident opened; During, the
	// incident until it resolved or Now.
	Before, During CheckStats
}

// CheckStats aggregates the probe results of one period.
type CheckStats struct {
	From, To time.Time
	// Locations are sorted by name.
	Locations []LocationCounts
	// StatusCodes counts responses by HTTP status; 0 means no response.
	StatusCodes map[int]int
	// Errors are the most frequent error messages, most frequent first.
	Errors []ErrorCount
	// P50Ms and P95Ms are latency percentiles of successful checks; nil
	// without any.
	P50Ms, P95Ms *float64
	// FirstFailure and LastFailure are nil without failures.
	FirstFailure, LastFailure *time.Time
}

type LocationCounts struct {
	Location            string
	Successes, Failures int
}

type ErrorCount struct {
	Message string
	Count   int
}

// IncidentSummary is a written summary and what it cost.
type IncidentSummary struct {
	Text                      string
	Model                     string
	InputTokens, OutputTokens int64
}

// IncidentSummarizer writes a summary; it returns ErrSummaryRefused when
// the model declines.
type IncidentSummarizer interface {
	Summarize(ctx context.Context, input SummaryInput) (IncidentSummary, error)
}

// SummaryStore reads what a summary is written from and stores it.
type SummaryStore interface {
	// SummaryInput returns ErrNotFound if the incident does not exist.
	SummaryInput(ctx context.Context, incidentID string, now time.Time) (*SummaryInput, error)
	// SaveSummary stores the summary and returns the updated incident;
	// ErrNotFound if it was deleted meanwhile.
	SaveSummary(ctx context.Context, incidentID string, summary IncidentSummary, at time.Time) (*Incident, error)
}
