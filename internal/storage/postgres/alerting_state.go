package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/askii12/api-observatory/internal/domain"
)

// AlertingState reads the counts behind the alerting gauges. Each count is
// served by a partial index (open incidents, pending notifications).
func AlertingState(ctx context.Context, db *sql.DB) (domain.AlertingState, error) {
	const query = `
		SELECT
			(SELECT COUNT(*) FROM incidents WHERE resolved_at IS NULL),
			(SELECT COUNT(*) FROM notifications WHERE status = 'pending'),
			(SELECT COALESCE(
				EXTRACT(EPOCH FROM NOW() - MIN(next_attempt_at)) * 1000000, 0
			)::BIGINT
			FROM notifications
			WHERE status = 'pending' AND next_attempt_at <= NOW())
	`

	var state domain.AlertingState
	var overdueMicros int64
	if err := db.QueryRowContext(ctx, query).Scan(
		&state.OpenIncidents,
		&state.PendingNotifications,
		&overdueMicros,
	); err != nil {
		return domain.AlertingState{}, fmt.Errorf("read alerting state: %w", err)
	}
	state.OverdueAge = time.Duration(overdueMicros) * time.Microsecond

	return state, nil
}
