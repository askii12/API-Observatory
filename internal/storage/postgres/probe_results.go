package postgres

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/askii12/api-observatory/internal/domain"
)

type ProbeResultRepository struct {
	db *sql.DB
}

func NewProbeResultRepository(db *sql.DB) *ProbeResultRepository {
	return &ProbeResultRepository{db: db}
}

// Create inserts a probe result without evaluating alerts. The worker uses
// Record; Create remains for tests and data seeding.
func (r *ProbeResultRepository) Create(
	ctx context.Context,
	result domain.ProbeResult,
) error {
	return insertProbeResult(ctx, r.db, result)
}

// execer is satisfied by *sql.DB and *sql.Tx.
type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func insertProbeResult(ctx context.Context, db execer, result domain.ProbeResult) error {
	const query = `
		INSERT INTO probe_results (
			monitor_id,
			status,
			status_code,
			latency_ms,
			error_message,
			checked_at,
			location,
			maintenance,
			tls_expires_at
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
	`

	_, err := db.ExecContext(
		ctx,
		query,
		result.MonitorID,
		result.Status,
		result.StatusCode,
		result.LatencyMs,
		result.ErrorMessage,
		result.CheckedAt,
		resultLocation(result),
		result.Maintenance,
		result.TLSExpiresAt,
	)
	if isForeignKeyViolation(err) {
		// monitor_id is the only foreign key: the monitor does not exist,
		// typically because it was deleted while being probed.
		return fmt.Errorf("create probe result: monitor %s: %w", result.MonitorID, domain.ErrNotFound)
	}
	if err != nil {
		return fmt.Errorf("create probe result: %w", err)
	}

	return nil
}
func (r *ProbeResultRepository) ListByMonitorID(
	ctx context.Context,
	monitorID string,
	limit int,
	offset int,
) ([]domain.ProbeResult, error) {
	if limit <= 0 {
		return nil, fmt.Errorf("limit must be positive")
	}

	if offset < 0 {
		return nil, fmt.Errorf("offset must not be negative")
	}

	const query = `
		SELECT
			id,
			monitor_id,
			status,
			status_code,
			latency_ms,
			error_message,
			checked_at,
			location,
			maintenance,
			tls_expires_at
		FROM probe_results
		WHERE monitor_id = $1
		ORDER BY checked_at DESC, id DESC
		LIMIT $2
		OFFSET $3
	`

	rows, err := r.db.QueryContext(ctx, query, monitorID, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("list probe results: %w", err)
	}
	defer rows.Close()

	results := make([]domain.ProbeResult, 0)

	for rows.Next() {
		var result domain.ProbeResult

		if err := rows.Scan(
			&result.ID,
			&result.MonitorID,
			&result.Status,
			&result.StatusCode,
			&result.LatencyMs,
			&result.ErrorMessage,
			&result.CheckedAt,
			&result.Location,
			&result.Maintenance,
			&result.TLSExpiresAt,
		); err != nil {
			return nil, fmt.Errorf("scan probe result: %w", err)
		}

		results = append(results, result)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate probe results: %w", err)
	}

	return results, nil
}

var _ domain.ProbeResultRepository = (*ProbeResultRepository)(nil)

// resultLocation is where a result was checked; results without one
// belong to the default location (ADR-0011).
func resultLocation(result domain.ProbeResult) string {
	if result.Location == "" {
		return domain.DefaultLocation
	}
	return result.Location
}
