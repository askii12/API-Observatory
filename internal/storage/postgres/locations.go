package postgres

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/askii12/api-observatory/internal/domain"
)

// ListLocations returns the monitor's state in each active location,
// sorted by name (ADR-0011). It returns ErrNotFound if the monitor does not
// exist.
func (r *MonitorRepository) ListLocations(ctx context.Context, monitorID string) ([]domain.LocationState, error) {
	var exists bool
	err := r.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM monitors WHERE id = $1)`, monitorID).Scan(&exists)
	if isInvalidID(err) || (err == nil && !exists) {
		return nil, fmt.Errorf("monitor %s: %w", monitorID, domain.ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("find monitor: %w", err)
	}

	// The latest result per location walks idx_probe_results_monitor_checked
	// back to that location's newest row; active locations check often.
	rows, err := r.db.QueryContext(ctx, `
		SELECT wl.location, COALESCE(ml.down, FALSE), latest.status, latest.latency_ms, latest.checked_at
		FROM worker_locations AS wl
		LEFT JOIN monitor_locations AS ml
			ON ml.monitor_id = $1 AND ml.location = wl.location
		LEFT JOIN LATERAL (
			SELECT pr.status, pr.latency_ms, pr.checked_at
			FROM probe_results AS pr
			WHERE pr.monitor_id = $1 AND pr.location = wl.location
			ORDER BY pr.checked_at DESC
			LIMIT 1
		) AS latest ON TRUE
		WHERE `+activeLocationSQL+`
		ORDER BY wl.location
	`, monitorID)
	if err != nil {
		return nil, fmt.Errorf("list monitor locations: %w", err)
	}
	defer rows.Close()

	locations := make([]domain.LocationState, 0)
	for rows.Next() {
		var (
			state     domain.LocationState
			status    sql.NullString
			latencyMs sql.NullInt64
			checkedAt sql.NullTime
		)
		if err := rows.Scan(&state.Location, &state.Down, &status, &latencyMs, &checkedAt); err != nil {
			return nil, fmt.Errorf("scan monitor location: %w", err)
		}
		if status.Valid {
			state.LastCheck = &domain.LocationCheck{
				Status:    domain.ProbeStatus(status.String),
				LatencyMs: latencyMs.Int64,
				CheckedAt: checkedAt.Time.UTC(),
			}
		}
		locations = append(locations, state)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate monitor locations: %w", err)
	}
	return locations, nil
}
