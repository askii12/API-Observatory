package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/askii12/api-observatory/internal/domain"
)

type MonitorRepository struct {
	db *sql.DB
}

func NewMonitorRepository(db *sql.DB) *MonitorRepository {
	return &MonitorRepository{db: db}
}

// monitorColumns lists the columns scanMonitor reads, in its order.
const monitorColumns = `
	id, name, url, interval_seconds, timeout_ms, enabled,
	alerts_enabled, failure_threshold, recovery_threshold,
	next_run_at, created_at, updated_at, slo_target`

// rowScanner is satisfied by *sql.Row and *sql.Rows.
type rowScanner interface {
	Scan(dest ...any) error
}

func scanMonitor(row rowScanner, monitor *domain.Monitor) error {
	var sloTarget sql.NullFloat64
	err := row.Scan(
		&monitor.ID,
		&monitor.Name,
		&monitor.URL,
		&monitor.IntervalSeconds,
		&monitor.TimeoutMs,
		&monitor.Enabled,
		&monitor.AlertsEnabled,
		&monitor.FailureThreshold,
		&monitor.RecoveryThreshold,
		&monitor.NextRunAt,
		&monitor.CreatedAt,
		&monitor.UpdatedAt,
		&sloTarget,
	)
	monitor.SLOTarget = nil
	if err == nil && sloTarget.Valid {
		monitor.SLOTarget = &sloTarget.Float64
	}
	return err
}

func (r *MonitorRepository) Create(
	ctx context.Context,
	monitor *domain.Monitor,
) error {
	query := `
		INSERT INTO monitors (
			name, url, interval_seconds, timeout_ms, enabled,
			alerts_enabled, failure_threshold, recovery_threshold, slo_target
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		RETURNING
			id, next_run_at, created_at, updated_at
	`

	return r.db.QueryRowContext(
		ctx,
		query,
		monitor.Name,
		monitor.URL,
		monitor.IntervalSeconds,
		monitor.TimeoutMs,
		monitor.Enabled,
		monitor.AlertsEnabled,
		monitor.FailureThreshold,
		monitor.RecoveryThreshold,
		monitor.SLOTarget,
	).Scan(
		&monitor.ID,
		&monitor.NextRunAt,
		&monitor.CreatedAt,
		&monitor.UpdatedAt,
	)
}

func (r *MonitorRepository) List(
	ctx context.Context,
) ([]domain.Monitor, error) {
	query := `SELECT ` + monitorColumns + `
		FROM monitors
		ORDER BY created_at DESC
	`

	rows, err := r.db.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	monitors := make([]domain.Monitor, 0)

	for rows.Next() {
		var monitor domain.Monitor

		if err := scanMonitor(rows, &monitor); err != nil {
			return nil, err
		}

		monitors = append(monitors, monitor)
	}

	if err := rows.Err(); err != nil {
		return nil, err
	}

	return monitors, nil
}

func (r *MonitorRepository) GetByID(
	ctx context.Context,
	id string,
) (*domain.Monitor, error) {
	query := `SELECT ` + monitorColumns + `
		FROM monitors
		WHERE id = $1
	`

	var monitor domain.Monitor

	err := scanMonitor(r.db.QueryRowContext(ctx, query, id), &monitor)

	if errors.Is(err, sql.ErrNoRows) || isInvalidID(err) {
		return nil, fmt.Errorf("monitor %s: %w", id, domain.ErrNotFound)
	}
	if err != nil {
		return nil, err
	}

	return &monitor, nil
}

// Update replaces the monitor's editable fields. It does not touch the
// schedule or the alert counters: a changed threshold applies from the next
// probe on, to the streak so far.
func (r *MonitorRepository) Update(
	ctx context.Context,
	monitor *domain.Monitor,
) error {
	query := `
		UPDATE monitors
		SET
			name = $1,
			url = $2,
			interval_seconds = $3,
			timeout_ms = $4,
			enabled = $5,
			alerts_enabled = $6,
			failure_threshold = $7,
			recovery_threshold = $8,
			slo_target = $9,
			updated_at = NOW()
		WHERE id = $10
		RETURNING ` + monitorColumns

	err := scanMonitor(r.db.QueryRowContext(
		ctx,
		query,
		monitor.Name,
		monitor.URL,
		monitor.IntervalSeconds,
		monitor.TimeoutMs,
		monitor.Enabled,
		monitor.AlertsEnabled,
		monitor.FailureThreshold,
		monitor.RecoveryThreshold,
		monitor.SLOTarget,
		monitor.ID,
	), monitor)
	if errors.Is(err, sql.ErrNoRows) || isInvalidID(err) {
		return fmt.Errorf("monitor %s: %w", monitor.ID, domain.ErrNotFound)
	}

	return err
}

func (r *MonitorRepository) Delete(
	ctx context.Context,
	id string,
) error {
	query := `DELETE FROM monitors WHERE id = $1`

	result, err := r.db.ExecContext(ctx, query, id)
	if isInvalidID(err) {
		return fmt.Errorf("monitor %s: %w", id, domain.ErrNotFound)
	}
	if err != nil {
		return err
	}

	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}

	if affected == 0 {
		return fmt.Errorf("monitor %s: %w", id, domain.ErrNotFound)
	}

	return nil
}

func (r *MonitorRepository) ClaimDue(
	ctx context.Context,
	workerID string,
	limit int,
	leaseDuration time.Duration,
) ([]domain.Monitor, error) {
	workerID = strings.TrimSpace(workerID)

	if workerID == "" {
		return nil, fmt.Errorf("worker ID must not be empty")
	}

	if limit <= 0 {
		return nil, fmt.Errorf("limit must be positive")
	}

	if leaseDuration < time.Microsecond {
		return nil, fmt.Errorf("lease duration must be at least one microsecond")
	}

	// RETURNING lists monitorColumns qualified with m: due_monitors also has
	// an id column.
	const query = `
        WITH due_monitors AS (
            SELECT id
            FROM monitors
            WHERE enabled = TRUE
              AND next_run_at <= NOW()
              AND (
                  lease_expires_at IS NULL
                  OR lease_expires_at <= NOW()
              )
            ORDER BY next_run_at ASC, id ASC
            LIMIT $1
            FOR UPDATE SKIP LOCKED
        )
        UPDATE monitors AS m
        SET
            lease_owner = $2,
            lease_expires_at = NOW() + ($3 * INTERVAL '1 microsecond')
        FROM due_monitors AS due
        WHERE m.id = due.id
        RETURNING
            m.id, m.name, m.url, m.interval_seconds, m.timeout_ms, m.enabled,
            m.alerts_enabled, m.failure_threshold, m.recovery_threshold,
            m.next_run_at, m.created_at, m.updated_at, m.slo_target
    `

	rows, err := r.db.QueryContext(
		ctx,
		query,
		limit,
		workerID,
		leaseDuration.Microseconds(),
	)
	if err != nil {
		return nil, fmt.Errorf("claim due monitors: %w", err)
	}
	defer rows.Close()

	monitors := make([]domain.Monitor, 0)

	for rows.Next() {
		var monitor domain.Monitor

		if err := scanMonitor(rows, &monitor); err != nil {
			return nil, fmt.Errorf("scan claimed monitor: %w", err)
		}

		monitors = append(monitors, monitor)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate claimed monitors: %w", err)
	}

	return monitors, nil
}

// Complete schedules the next run and releases the monitor lease.
func (r *MonitorRepository) Complete(
	ctx context.Context,
	monitorID string,
	workerID string,
) error {
	monitorID = strings.TrimSpace(monitorID)
	workerID = strings.TrimSpace(workerID)

	if monitorID == "" {
		return fmt.Errorf("monitor ID must not be empty")
	}

	if workerID == "" {
		return fmt.Errorf("worker ID must not be empty")
	}

	const query = `
        UPDATE monitors
        SET
            next_run_at = NOW() + (interval_seconds * INTERVAL '1 second'),
            lease_owner = NULL,
            lease_expires_at = NULL
        WHERE id = $1
          AND lease_owner = $2
          AND lease_expires_at > NOW()
    `

	result, err := r.db.ExecContext(ctx, query, monitorID, workerID)
	if err != nil {
		return fmt.Errorf("complete monitor: %w", err)
	}

	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("get completed monitor rows affected: %w", err)
	}

	if affected == 0 {
		return fmt.Errorf(
			"monitor %s, worker %s: %w",
			monitorID,
			workerID,
			domain.ErrLeaseLost,
		)
	}

	return nil
}

// Release releases a monitor lease and schedules a retry.
func (r *MonitorRepository) Release(
	ctx context.Context,
	monitorID string,
	workerID string,
	retryAfter time.Duration,
) error {
	monitorID = strings.TrimSpace(monitorID)
	workerID = strings.TrimSpace(workerID)

	if monitorID == "" {
		return fmt.Errorf("monitor ID must not be empty")
	}

	if workerID == "" {
		return fmt.Errorf("worker ID must not be empty")
	}

	if retryAfter < time.Microsecond {
		return fmt.Errorf("retry delay must be at least one microsecond")
	}

	const query = `
        UPDATE monitors
        SET
            next_run_at = NOW() + ($3 * INTERVAL '1 microsecond'),
            lease_owner = NULL,
            lease_expires_at = NULL
        WHERE id = $1
          AND lease_owner = $2
          AND lease_expires_at > NOW()
    `

	result, err := r.db.ExecContext(
		ctx,
		query,
		monitorID,
		workerID,
		retryAfter.Microseconds(),
	)
	if err != nil {
		return fmt.Errorf("release monitor: %w", err)
	}

	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("get released monitor rows affected: %w", err)
	}

	if affected == 0 {
		return fmt.Errorf(
			"monitor %s, worker %s: %w",
			monitorID,
			workerID,
			domain.ErrLeaseLost,
		)
	}

	return nil
}
