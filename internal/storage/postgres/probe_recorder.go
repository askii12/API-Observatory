package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/askii12/api-observatory/internal/domain"
)

// Record saves a probe result and applies it to the monitor's alert rule in
// one transaction (ADR-0004): the result, the monitor's counters and any
// incident change are committed together or not at all.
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

	var rule domain.AlertRule
	var counters domain.AlertCounters

	err = tx.QueryRowContext(ctx, `
		SELECT
			alerts_enabled, failure_threshold, recovery_threshold,
			consecutive_failures, consecutive_successes
		FROM monitors
		WHERE id = $1
		FOR UPDATE
	`, result.MonitorID).Scan(
		&rule.Enabled,
		&rule.FailureThreshold,
		&rule.RecoveryThreshold,
		&counters.ConsecutiveFailures,
		&counters.ConsecutiveSuccesses,
	)
	if errors.Is(err, sql.ErrNoRows) || isInvalidID(err) {
		// Typically deleted while being probed.
		return domain.IncidentChange{}, fmt.Errorf("record probe result: monitor %s: %w", result.MonitorID, domain.ErrNotFound)
	}
	if err != nil {
		return domain.IncidentChange{}, fmt.Errorf("lock monitor: %w", err)
	}

	var openIncidentID sql.NullString
	err = tx.QueryRowContext(ctx, `
		SELECT id FROM incidents
		WHERE monitor_id = $1 AND resolved_at IS NULL
	`, result.MonitorID).Scan(&openIncidentID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return domain.IncidentChange{}, fmt.Errorf("find open incident: %w", err)
	}

	if err = insertProbeResult(ctx, tx, result); err != nil {
		return domain.IncidentChange{}, err
	}

	counters, transition := domain.EvaluateProbe(rule, counters, openIncidentID.Valid, result.Status)

	if _, err = tx.ExecContext(ctx, `
		UPDATE monitors
		SET consecutive_failures = $2, consecutive_successes = $3
		WHERE id = $1
	`, result.MonitorID, counters.ConsecutiveFailures, counters.ConsecutiveSuccesses); err != nil {
		return domain.IncidentChange{}, fmt.Errorf("update alert counters: %w", err)
	}

	change = domain.IncidentChange{Transition: transition}

	switch transition {
	case domain.IncidentOpened:
		err = tx.QueryRowContext(ctx, `
			INSERT INTO incidents (monitor_id, opened_at, failure_count, last_error)
			VALUES ($1, $2, $3, $4)
			RETURNING id
		`, result.MonitorID, result.CheckedAt, counters.ConsecutiveFailures, result.ErrorMessage).Scan(&change.IncidentID)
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
			`, openIncidentID.String, result.ErrorMessage); err != nil {
				return domain.IncidentChange{}, fmt.Errorf("update incident error: %w", err)
			}
		}
	}

	if err = tx.Commit(); err != nil {
		return domain.IncidentChange{}, fmt.Errorf("commit record transaction: %w", err)
	}

	return change, nil
}
