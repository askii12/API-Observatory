package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/askii12/api-observatory/internal/domain"
)

// maxSummaryErrorLength bounds each error message given to a summary.
const maxSummaryErrorLength = 300

// SummaryInput gathers what an AI summary of the incident is written from
// (ADR-0012): the monitor's settings without its URL, and aggregates over
// its checks before and during the incident.
func (r *IncidentRepository) SummaryInput(ctx context.Context, incidentID string, now time.Time) (*domain.SummaryInput, error) {
	var (
		input     domain.SummaryInput
		sloTarget sql.NullFloat64
	)
	err := r.db.QueryRowContext(ctx, `
		SELECT
			i.id, i.monitor_id, i.kind, i.opened_at, i.resolved_at, i.failure_count, i.last_error,
			i.summary, i.summary_model, i.summary_created_at,
			m.name, m.interval_seconds, m.alerts_enabled, m.failure_threshold, m.recovery_threshold, m.slo_target
		FROM incidents AS i
		JOIN monitors AS m ON m.id = i.monitor_id
		WHERE i.id = $1
	`, incidentID).Scan(
		&input.Incident.ID, &input.Incident.MonitorID, &input.Incident.Kind, &input.Incident.OpenedAt,
		nullTimeDest{&input.Incident.ResolvedAt}, &input.Incident.FailureCount, nullStringDest{&input.Incident.LastError},
		nullStringDest{&input.Incident.Summary}, nullStringDest{&input.Incident.SummaryModel}, nullTimeDest{&input.Incident.SummaryCreatedAt},
		&input.MonitorName, &input.IntervalSeconds, &input.AlertsEnabled, &input.FailureThreshold, &input.RecoveryThreshold, &sloTarget,
	)
	if errors.Is(err, sql.ErrNoRows) || isInvalidID(err) {
		return nil, fmt.Errorf("incident %s: %w", incidentID, domain.ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("read incident: %w", err)
	}
	if sloTarget.Valid {
		input.SLOTarget = &sloTarget.Float64
	}

	input.Now = now
	end := now
	if input.Incident.ResolvedAt != nil {
		end = *input.Incident.ResolvedAt
	}
	opened := input.Incident.OpenedAt
	monitorID := input.Incident.MonitorID

	if input.Before, err = r.checkStats(ctx, monitorID, opened.Add(-domain.SummaryLeadTime), opened); err != nil {
		return nil, err
	}
	// The window includes its end, so the check that resolved the incident
	// counts.
	if input.During, err = r.checkStats(ctx, monitorID, opened, end.Add(time.Microsecond)); err != nil {
		return nil, err
	}
	input.During.To = end
	return &input, nil
}

// checkStats aggregates the monitor's checks in [from, to). Each query is
// served by idx_probe_results_monitor_checked.
func (r *IncidentRepository) checkStats(ctx context.Context, monitorID string, from, to time.Time) (domain.CheckStats, error) {
	stats := domain.CheckStats{From: from, To: to, StatusCodes: map[int]int{}}
	const window = `monitor_id = $1 AND checked_at >= $2 AND checked_at < $3`

	rows, err := r.db.QueryContext(ctx, `
		SELECT location,
			COUNT(*) FILTER (WHERE status = 'success'),
			COUNT(*) FILTER (WHERE status = 'failure')
		FROM probe_results WHERE `+window+`
		GROUP BY location ORDER BY location
	`, monitorID, from, to)
	if err != nil {
		return stats, fmt.Errorf("count checks by location: %w", err)
	}
	for rows.Next() {
		var c domain.LocationCounts
		if err := rows.Scan(&c.Location, &c.Successes, &c.Failures); err != nil {
			rows.Close()
			return stats, fmt.Errorf("scan location counts: %w", err)
		}
		stats.Locations = append(stats.Locations, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return stats, fmt.Errorf("count checks by location: %w", err)
	}

	rows, err = r.db.QueryContext(ctx, `
		SELECT COALESCE(status_code, 0), COUNT(*)
		FROM probe_results WHERE `+window+`
		GROUP BY 1
	`, monitorID, from, to)
	if err != nil {
		return stats, fmt.Errorf("count status codes: %w", err)
	}
	for rows.Next() {
		var code, count int
		if err := rows.Scan(&code, &count); err != nil {
			rows.Close()
			return stats, fmt.Errorf("scan status codes: %w", err)
		}
		stats.StatusCodes[code] = count
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return stats, fmt.Errorf("count status codes: %w", err)
	}

	rows, err = r.db.QueryContext(ctx, `
		SELECT LEFT(error_message, $4), COUNT(*)
		FROM probe_results WHERE `+window+` AND error_message IS NOT NULL
		GROUP BY 1
		ORDER BY 2 DESC, 1
		LIMIT $5
	`, monitorID, from, to, maxSummaryErrorLength, domain.MaxSummaryErrors)
	if err != nil {
		return stats, fmt.Errorf("count errors: %w", err)
	}
	for rows.Next() {
		var e domain.ErrorCount
		if err := rows.Scan(&e.Message, &e.Count); err != nil {
			rows.Close()
			return stats, fmt.Errorf("scan errors: %w", err)
		}
		stats.Errors = append(stats.Errors, e)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return stats, fmt.Errorf("count errors: %w", err)
	}

	var p50, p95 sql.NullFloat64
	var first, last sql.NullTime
	if err := r.db.QueryRowContext(ctx, `
		SELECT
			percentile_cont(0.5) WITHIN GROUP (ORDER BY latency_ms) FILTER (WHERE status = 'success'),
			percentile_cont(0.95) WITHIN GROUP (ORDER BY latency_ms) FILTER (WHERE status = 'success'),
			MIN(checked_at) FILTER (WHERE status = 'failure'),
			MAX(checked_at) FILTER (WHERE status = 'failure')
		FROM probe_results WHERE `+window+`
	`, monitorID, from, to).Scan(&p50, &p95, &first, &last); err != nil {
		return stats, fmt.Errorf("summarise latency: %w", err)
	}
	if p50.Valid {
		stats.P50Ms, stats.P95Ms = &p50.Float64, &p95.Float64
	}
	stats.FirstFailure, stats.LastFailure = nullTime(first), nullTime(last)
	return stats, nil
}

// SaveSummary stores an incident's summary, replacing any earlier one.
func (r *IncidentRepository) SaveSummary(ctx context.Context, incidentID string, summary domain.IncidentSummary, at time.Time) (*domain.Incident, error) {
	var incident domain.Incident
	err := scanIncident(r.db.QueryRowContext(ctx, `
		UPDATE incidents
		SET summary = $2, summary_model = $3, summary_created_at = $4
		WHERE id = $1
		RETURNING `+incidentColumns,
		incidentID, summary.Text, summary.Model, at,
	), &incident)
	if errors.Is(err, sql.ErrNoRows) || isInvalidID(err) {
		return nil, fmt.Errorf("incident %s: %w", incidentID, domain.ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("save summary: %w", err)
	}
	return &incident, nil
}

// nullTimeDest and nullStringDest scan a nullable column into a pointer
// field.
type nullTimeDest struct{ dest **time.Time }

func (d nullTimeDest) Scan(src any) error {
	var t sql.NullTime
	if err := t.Scan(src); err != nil {
		return err
	}
	*d.dest = nullTime(t)
	return nil
}

type nullStringDest struct{ dest **string }

func (d nullStringDest) Scan(src any) error {
	var s sql.NullString
	if err := s.Scan(src); err != nil {
		return err
	}
	*d.dest = nullString(s)
	return nil
}

var _ domain.SummaryStore = (*IncidentRepository)(nil)
