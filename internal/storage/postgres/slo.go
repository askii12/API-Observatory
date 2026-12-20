package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/askii12/api-observatory/internal/domain"
)

type SLORepository struct {
	db *sql.DB
}

func NewSLORepository(db *sql.DB) *SLORepository {
	return &SLORepository{db: db}
}

// CountChecks counts a monitor's checks in [windowStart, windowEnd) and in
// each burn-rate period ending at windowEnd, in one scan of the
// (monitor_id, checked_at) index (ADR-0008).
func (r *SLORepository) CountChecks(
	ctx context.Context,
	monitorID string,
	windowStart time.Time,
	windowEnd time.Time,
) (*domain.SLOCounts, error) {
	if !windowStart.Before(windowEnd) {
		return nil, fmt.Errorf("window start must be before its end")
	}

	periods := domain.BurnRatePeriods
	args := []any{monitorID, windowStart, windowEnd}
	columns := ""
	for _, period := range periods {
		// A period longer than the window counts the whole window.
		start := windowEnd.Add(-period)
		if start.Before(windowStart) {
			start = windowStart
		}
		args = append(args, start)
		n := len(args)
		columns += fmt.Sprintf(`,
			COUNT(*) FILTER (WHERE checked_at >= $%d),
			COUNT(*) FILTER (WHERE checked_at >= $%d AND status = 'failure')`, n, n)
	}

	query := `
		SELECT
			COUNT(*),
			COUNT(*) FILTER (WHERE status = 'failure'),
			MIN(checked_at)` + columns + `
		FROM probe_results
		WHERE monitor_id = $1
		  AND checked_at >= $2
		  AND checked_at < $3
		  AND NOT maintenance`

	counts := domain.SLOCounts{Periods: make([]domain.CheckCounts, len(periods))}
	var dataFrom sql.NullTime
	dest := []any{&counts.Window.Total, &counts.Window.Failed, &dataFrom}
	for i := range counts.Periods {
		dest = append(dest, &counts.Periods[i].Total, &counts.Periods[i].Failed)
	}

	if err := r.db.QueryRowContext(ctx, query, args...).Scan(dest...); err != nil {
		return nil, fmt.Errorf("count checks for SLO: %w", err)
	}
	if dataFrom.Valid {
		counts.DataFrom = &dataFrom.Time
	}
	return &counts, nil
}
