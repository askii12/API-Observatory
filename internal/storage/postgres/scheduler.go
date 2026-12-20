package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/askii12/api-observatory/internal/domain"
)

// MonitorScheduler claims and completes the checks of one location
// (ADR-0011): each monitor has a schedule and a lease per location in
// monitor_locations, so every location checks every monitor.
type MonitorScheduler struct {
	db       *sql.DB
	location string
}

// NewMonitorScheduler returns the scheduler of the given location, which
// must satisfy domain.ValidLocation.
func NewMonitorScheduler(db *sql.DB, location string) (*MonitorScheduler, error) {
	if !domain.ValidLocation(location) {
		return nil, fmt.Errorf("invalid location %q", location)
	}
	return &MonitorScheduler{db: db, location: location}, nil
}

// heartbeat marks the location active and gives it a schedule for every
// monitor that has none, due at once: a new monitor or a new location is
// picked up on the next poll. The anti-join is served by the primary key.
func (s *MonitorScheduler) heartbeat(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, `
		WITH beat AS (
			INSERT INTO worker_locations (location, last_seen_at)
			VALUES ($1, NOW())
			ON CONFLICT (location) DO UPDATE SET last_seen_at = EXCLUDED.last_seen_at
		)
		INSERT INTO monitor_locations (monitor_id, location)
		SELECT m.id, $1
		FROM monitors AS m
		WHERE NOT EXISTS (
			SELECT 1 FROM monitor_locations AS ml
			WHERE ml.monitor_id = m.id AND ml.location = $1
		)
		ON CONFLICT DO NOTHING
	`, s.location); err != nil {
		return fmt.Errorf("location heartbeat: %w", err)
	}
	return nil
}

// ClaimDue records the location's heartbeat, then leases up to limit of its
// due schedules of enabled monitors. A claimed monitor's NextRunAt is this
// location's.
func (s *MonitorScheduler) ClaimDue(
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

	if err := s.heartbeat(ctx); err != nil {
		return nil, err
	}

	const query = `
        WITH due AS (
            SELECT ml.monitor_id
            FROM monitor_locations AS ml
            JOIN monitors AS m ON m.id = ml.monitor_id
            WHERE ml.location = $4
              AND m.enabled = TRUE
              AND ml.next_run_at <= NOW()
              AND (
                  ml.lease_expires_at IS NULL
                  OR ml.lease_expires_at <= NOW()
              )
            ORDER BY ml.next_run_at ASC, ml.monitor_id ASC
            LIMIT $1
            FOR UPDATE OF ml SKIP LOCKED
        ),
        claimed AS (
            UPDATE monitor_locations AS ml
            SET
                lease_owner = $2,
                lease_expires_at = NOW() + ($3 * INTERVAL '1 microsecond')
            FROM due
            WHERE ml.monitor_id = due.monitor_id AND ml.location = $4
            RETURNING ml.monitor_id, ml.next_run_at
        )
        SELECT
            m.id, m.name, m.url, m.interval_seconds, m.timeout_ms, m.enabled,
            m.alerts_enabled, m.failure_threshold, m.recovery_threshold,
            claimed.next_run_at, m.created_at, m.updated_at, m.slo_target, m.public, m.public_name, m.tls_expiry_days,
            array_to_json(m.expected_status_codes)::text, m.body_contains, m.method, m.headers::text,
            array_to_json(m.tags)::text, m.status_group, m.reminder_minutes
        FROM claimed
        JOIN monitors AS m ON m.id = claimed.monitor_id
        ORDER BY claimed.next_run_at ASC, m.id ASC
    `

	rows, err := s.db.QueryContext(
		ctx,
		query,
		limit,
		workerID,
		leaseDuration.Microseconds(),
		s.location,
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

// Complete schedules the location's next check and releases its lease.
func (s *MonitorScheduler) Complete(
	ctx context.Context,
	monitorID string,
	workerID string,
) error {
	return s.reschedule(ctx, "complete", monitorID, workerID, `m.interval_seconds * INTERVAL '1 second'`, nil)
}

// Release gives up the lease without completing the check, and retries it
// after retryAfter.
func (s *MonitorScheduler) Release(
	ctx context.Context,
	monitorID string,
	workerID string,
	retryAfter time.Duration,
) error {
	if retryAfter < time.Microsecond {
		return fmt.Errorf("retry delay must be at least one microsecond")
	}
	micros := retryAfter.Microseconds()
	return s.reschedule(ctx, "release", monitorID, workerID, `$4 * INTERVAL '1 microsecond'`, &micros)
}

// reschedule sets the next check to NOW() + delay and clears the lease, if
// workerID still holds it; otherwise it returns ErrLeaseLost.
func (s *MonitorScheduler) reschedule(
	ctx context.Context,
	action, monitorID, workerID, delay string,
	delayArg *int64,
) error {
	monitorID = strings.TrimSpace(monitorID)
	workerID = strings.TrimSpace(workerID)

	if monitorID == "" {
		return fmt.Errorf("monitor ID must not be empty")
	}

	if workerID == "" {
		return fmt.Errorf("worker ID must not be empty")
	}

	query := `
        UPDATE monitor_locations AS ml
        SET
            next_run_at = NOW() + (` + delay + `),
            lease_owner = NULL,
            lease_expires_at = NULL
        FROM monitors AS m
        WHERE m.id = ml.monitor_id
          AND ml.monitor_id = $1
          AND ml.location = $3
          AND ml.lease_owner = $2
          AND ml.lease_expires_at > NOW()
    `
	args := []any{monitorID, workerID, s.location}
	if delayArg != nil {
		args = append(args, *delayArg)
	}

	result, err := s.db.ExecContext(ctx, query, args...)
	if isInvalidID(err) {
		return fmt.Errorf("monitor %s, worker %s: %w", monitorID, workerID, domain.ErrLeaseLost)
	}
	if err != nil {
		return fmt.Errorf("%s monitor: %w", action, err)
	}

	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("get %sd monitor rows affected: %w", action, err)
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
