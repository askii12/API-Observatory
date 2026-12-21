package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/askii12/api-observatory/internal/domain"
)

// Record saves a probe result and applies it to the monitor's alert rule in
// one transaction (ADR-0004): the result, its location's counters, any
// incident change and its notifications are committed together or not at all.
//
// The counters and the down flag are per location; the down incident opens
// when more than half of the active locations are down and resolves when
// half or fewer are (ADR-0011). With one location that is the plain rule.
//
// The monitor row is locked first, so results of one monitor are applied one
// at a time even if two workers' leases overlapped. The partial unique index
// on open incidents backs this up: a second open incident cannot be created.
func (r *ProbeResultRepository) Record(
	ctx context.Context,
	result domain.ProbeResult,
) (change domain.IncidentChange, err error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return domain.IncidentChange{}, fmt.Errorf("begin record transaction: %w", err)
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()

	result.Location = resultLocation(result)

	var rule domain.AlertRule

	// A maintenance window covering the check marks it and keeps the
	// incident closed (ADR-0016).
	err = tx.QueryRowContext(ctx, `
		SELECT alerts_enabled, failure_threshold, recovery_threshold, `+inMaintenanceSQL+`
		FROM monitors
		WHERE id = $1
		FOR UPDATE
	`, result.MonitorID, result.CheckedAt).Scan(
		&rule.Enabled,
		&rule.FailureThreshold,
		&rule.RecoveryThreshold,
		&result.Maintenance,
	)
	if errors.Is(err, sql.ErrNoRows) || isInvalidID(err) {
		// Typically deleted while being probed.
		return domain.IncidentChange{}, fmt.Errorf("record probe result: monitor %s: %w", result.MonitorID, domain.ErrNotFound)
	}
	if err != nil {
		return domain.IncidentChange{}, fmt.Errorf("lock monitor: %w", err)
	}

	// The location's row exists once its workers have polled; a result
	// recorded without one (tests, seeding) creates it.
	var counters domain.AlertCounters
	var down bool
	err = tx.QueryRowContext(ctx, `
		INSERT INTO monitor_locations (monitor_id, location)
		VALUES ($1, $2)
		ON CONFLICT (monitor_id, location) DO UPDATE SET location = EXCLUDED.location
		RETURNING consecutive_failures, consecutive_successes, down
	`, result.MonitorID, result.Location).Scan(&counters.ConsecutiveFailures, &counters.ConsecutiveSuccesses, &down)
	if err != nil {
		return domain.IncidentChange{}, fmt.Errorf("lock monitor location: %w", err)
	}

	var openIncidentID sql.NullString
	err = tx.QueryRowContext(ctx, `
		SELECT id FROM incidents
		WHERE monitor_id = $1 AND kind = 'down' AND resolved_at IS NULL
	`, result.MonitorID).Scan(&openIncidentID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return domain.IncidentChange{}, fmt.Errorf("find open incident: %w", err)
	}

	if err = insertProbeResult(ctx, tx, result); err != nil {
		return domain.IncidentChange{}, err
	}

	// The plain rule decides this location's state; the locations together
	// decide the incident.
	counters, locationTransition := domain.EvaluateProbe(rule, counters, down, result.Status)
	switch locationTransition {
	case domain.IncidentOpened:
		down = true
	case domain.IncidentResolved:
		down = false
	}

	if _, err = tx.ExecContext(ctx, `
		UPDATE monitor_locations
		SET consecutive_failures = $3, consecutive_successes = $4, down = $5
		WHERE monitor_id = $1 AND location = $2
	`, result.MonitorID, result.Location, counters.ConsecutiveFailures, counters.ConsecutiveSuccesses, down); err != nil {
		return domain.IncidentChange{}, fmt.Errorf("update alert counters: %w", err)
	}

	downLocations, active, err := locationStates(ctx, tx, result.MonitorID, result.Location)
	if err != nil {
		return domain.IncidentChange{}, err
	}
	transition := domain.EvaluateLocations(openIncidentID.Valid, len(downLocations), active)
	lastError := domain.DescribeDown(downLocations, active, result.ErrorMessage)

	change = domain.IncidentChange{Transition: transition}
	// The locations keep their state, so the incident opens with the first
	// check after the window if the monitor is still down.
	if transition == domain.IncidentOpened && result.Maintenance {
		transition = domain.IncidentUnchanged
		change = domain.IncidentChange{Suppressed: true}
	}

	switch transition {
	case domain.IncidentOpened:
		err = tx.QueryRowContext(ctx, `
			INSERT INTO incidents (monitor_id, opened_at, failure_count, last_error)
			VALUES ($1, $2, $3, $4)
			RETURNING id
		`, result.MonitorID, result.CheckedAt, max(counters.ConsecutiveFailures, 1), lastError).Scan(&change.IncidentID)
		if err != nil {
			return domain.IncidentChange{}, fmt.Errorf("open incident: %w", err)
		}

	case domain.IncidentResolved:
		change.IncidentID = openIncidentID.String
		// GREATEST: a result from an overlapping lease may carry a
		// checked_at earlier than the opening probe.
		if _, err = tx.ExecContext(ctx, `
			UPDATE incidents
			SET resolved_at = GREATEST(opened_at, $2)
			WHERE id = $1
		`, change.IncidentID, result.CheckedAt); err != nil {
			return domain.IncidentChange{}, fmt.Errorf("resolve incident: %w", err)
		}

	case domain.IncidentUnchanged:
		if openIncidentID.Valid && result.Status == domain.ProbeStatusFailure {
			if _, err = tx.ExecContext(ctx, `
				UPDATE incidents SET last_error = $2 WHERE id = $1
			`, openIncidentID.String, lastError); err != nil {
				return domain.IncidentChange{}, fmt.Errorf("update incident error: %w", err)
			}
		}
	}

	if transition != domain.IncidentUnchanged {
		if change.Notifications, err = queueNotifications(ctx, tx, change.IncidentID, transition); err != nil {
			return domain.IncidentChange{}, err
		}
	}

	if err = tx.Commit(); err != nil {
		return domain.IncidentChange{}, fmt.Errorf("commit record transaction: %w", err)
	}

	return change, nil
}

// queueNotifications writes the outbox rows for an incident change, one per
// enabled channel that receives the incident (ADR-0004): one without tags,
// or with any of the monitor's tags (ADR-0024). It runs in the transaction of the change, so a
// crash cannot leave one without the other.
func queueNotifications(ctx context.Context, tx *sql.Tx, incidentID string, transition domain.IncidentTransition) (int, error) {
	queued, err := tx.ExecContext(ctx, `
		INSERT INTO notifications (incident_id, channel_id, event)
		SELECT i.id, c.id, $2
		FROM incidents AS i
		JOIN monitors AS m ON m.id = i.monitor_id
		JOIN notification_channels AS c
		  ON c.enabled AND (cardinality(c.tags) = 0 OR c.tags && m.tags)
		WHERE i.id = $1
	`, incidentID, string(transition))
	if err != nil {
		return 0, fmt.Errorf("queue notifications: %w", err)
	}
	count, err := queued.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("queue notifications: %w", err)
	}
	return int(count), nil
}

// locationStates returns, among the active locations, those where the
// monitor is down (sorted), and how many locations are active. The
// recording location counts as active even before its first heartbeat.
func locationStates(ctx context.Context, tx *sql.Tx, monitorID, location string) (down []string, active int, err error) {
	var downList string
	err = tx.QueryRowContext(ctx, `
		WITH active AS (
			SELECT wl.location FROM worker_locations AS wl WHERE `+activeLocationSQL+`
			UNION
			SELECT $2::text
		)
		SELECT
			COALESCE(string_agg(a.location, ',' ORDER BY a.location) FILTER (WHERE ml.down), ''),
			COUNT(*)
		FROM active AS a
		LEFT JOIN monitor_locations AS ml
			ON ml.monitor_id = $1 AND ml.location = a.location
	`, monitorID, location).Scan(&downList, &active)
	if err != nil {
		return nil, 0, fmt.Errorf("count down locations: %w", err)
	}
	if downList != "" {
		down = strings.Split(downList, ",")
	}
	return down, active, nil
}
