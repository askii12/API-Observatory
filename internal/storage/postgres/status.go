package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/askii12/api-observatory/internal/domain"
)

// maxStatusIncidents bounds the incidents the public page lists.
const maxStatusIncidents = 50

// maxStatusMaintenance bounds the maintenance windows the public page lists.
const maxStatusMaintenance = 50

// StatusRepository reads the public status page (ADR-0013).
type StatusRepository struct {
	db *sql.DB
}

func NewStatusRepository(db *sql.DB) *StatusRepository {
	return &StatusRepository{db: db}
}

// PublicMonitors returns the public monitors under their display names,
// with daily check counts for the UTC days from `from` to today: closed
// days from monitor_daily_checks, today from probe_results.
func (r *StatusRepository) PublicMonitors(ctx context.Context, from, now time.Time) ([]domain.PublicMonitor, error) {
	today := utcDay(now)

	rows, err := r.db.QueryContext(ctx, `
		SELECT m.id, COALESCE(m.public_name, m.name), m.status_group, m.enabled,
			EXISTS (
				SELECT 1 FROM incidents AS i
				WHERE i.monitor_id = m.id AND i.kind = 'down' AND i.resolved_at IS NULL
			)
			, EXISTS (
				SELECT 1
				FROM maintenance_window_monitors AS wm
				JOIN maintenance_windows AS w ON w.id = wm.window_id
				WHERE wm.monitor_id = m.id AND w.starts_at <= $1 AND w.ends_at > $1
			)
		FROM monitors AS m
		WHERE m.public
	`, now)
	if err != nil {
		return nil, fmt.Errorf("list public monitors: %w", err)
	}
	monitors := make([]domain.PublicMonitor, 0)
	index := map[string]int{}
	for rows.Next() {
		m := domain.PublicMonitor{Counts: map[string]domain.DayCounts{}}
		if err := rows.Scan(&m.ID, &m.Name, nullStringDest{&m.Group}, &m.Enabled, &m.Down, &m.Maintenance); err != nil {
			rows.Close()
			return nil, fmt.Errorf("scan public monitor: %w", err)
		}
		index[m.ID] = len(monitors)
		monitors = append(monitors, m)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list public monitors: %w", err)
	}
	if len(monitors) == 0 {
		return monitors, nil
	}

	rows, err = r.db.QueryContext(ctx, `
		SELECT d.monitor_id, d.day, d.checks, d.failures
		FROM monitor_daily_checks AS d
		JOIN monitors AS m ON m.id = d.monitor_id
		WHERE m.public AND d.day >= $1::date AND d.day < $2::date
		UNION ALL
		SELECT r.monitor_id, $2::date, COUNT(*), COUNT(*) FILTER (WHERE r.status = 'failure')
		FROM probe_results AS r
		JOIN monitors AS m ON m.id = r.monitor_id
		WHERE m.public AND r.checked_at >= $3 AND NOT r.maintenance
		GROUP BY r.monitor_id
	`, utcDay(from).Format(domain.DateLayout), today.Format(domain.DateLayout), today)
	if err != nil {
		return nil, fmt.Errorf("read daily checks: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var (
			id  string
			day time.Time
			c   domain.DayCounts
		)
		if err := rows.Scan(&id, &day, &c.Checks, &c.Failures); err != nil {
			return nil, fmt.Errorf("scan daily checks: %w", err)
		}
		// A monitor made public after the first query is left out.
		if i, ok := index[id]; ok {
			monitors[i].Counts[day.Format(domain.DateLayout)] = c
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read daily checks: %w", err)
	}
	return monitors, nil
}

// PublicIncidents returns down incidents of public monitors that are open
// or resolved since `since`, newest first.
func (r *StatusRepository) PublicIncidents(ctx context.Context, since time.Time) ([]domain.PublicIncident, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT i.monitor_id, i.opened_at, i.resolved_at
		FROM incidents AS i
		JOIN monitors AS m ON m.id = i.monitor_id
		WHERE m.public AND i.kind = 'down' AND (i.resolved_at IS NULL OR i.resolved_at >= $1)
		ORDER BY i.opened_at DESC
		LIMIT $2
	`, since, maxStatusIncidents)
	if err != nil {
		return nil, fmt.Errorf("list public incidents: %w", err)
	}
	defer rows.Close()
	incidents := make([]domain.PublicIncident, 0)
	for rows.Next() {
		var in domain.PublicIncident
		var resolved sql.NullTime
		if err := rows.Scan(&in.MonitorID, &in.OpenedAt, &resolved); err != nil {
			return nil, fmt.Errorf("scan public incident: %w", err)
		}
		in.ResolvedAt = nullTime(resolved)
		incidents = append(incidents, in)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list public incidents: %w", err)
	}
	return incidents, nil
}

// PublicMaintenance returns the maintenance windows that are active at now
// or start before until and cover a public monitor, soonest first, with only
// their public monitors (ADR-0016).
func (r *StatusRepository) PublicMaintenance(ctx context.Context, now, until time.Time) ([]domain.PublicMaintenance, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT w.title, w.starts_at, w.ends_at, json_agg(wm.monitor_id ORDER BY wm.monitor_id)::text
		FROM maintenance_windows AS w
		JOIN maintenance_window_monitors AS wm ON wm.window_id = w.id
		JOIN monitors AS m ON m.id = wm.monitor_id
		WHERE m.public AND w.ends_at > $1 AND w.starts_at < $2
		GROUP BY w.id
		ORDER BY w.starts_at, w.id
		LIMIT $3
	`, now, until, maxStatusMaintenance)
	if err != nil {
		return nil, fmt.Errorf("list public maintenance: %w", err)
	}
	defer rows.Close()
	windows := make([]domain.PublicMaintenance, 0)
	for rows.Next() {
		var w domain.PublicMaintenance
		var ids string
		if err := rows.Scan(&w.Title, &w.StartsAt, &w.EndsAt, &ids); err != nil {
			return nil, fmt.Errorf("scan public maintenance: %w", err)
		}
		if err := json.Unmarshal([]byte(ids), &w.MonitorIDs); err != nil {
			return nil, fmt.Errorf("decode public maintenance monitors: %w", err)
		}
		w.StartsAt, w.EndsAt = w.StartsAt.UTC(), w.EndsAt.UTC()
		windows = append(windows, w)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list public maintenance: %w", err)
	}
	return windows, nil
}

// RefreshDailyChecks recomputes the daily check counts of yesterday and
// today (UTC) from probe_results (ADR-0013) and returns how many rows it
// stored. Rerunning it stores the same rows.
func (s *RuleStore) RefreshDailyChecks(ctx context.Context, now time.Time) (int, error) {
	from := utcDay(now).AddDate(0, 0, -1)
	result, err := s.db.ExecContext(ctx, `
		INSERT INTO monitor_daily_checks (monitor_id, day, checks, failures)
		SELECT monitor_id, (checked_at AT TIME ZONE 'UTC')::date, COUNT(*), COUNT(*) FILTER (WHERE status = 'failure')
		FROM probe_results
		WHERE checked_at >= $1 AND NOT maintenance
		GROUP BY 1, 2
		ON CONFLICT (monitor_id, day) DO UPDATE
		SET checks = EXCLUDED.checks, failures = EXCLUDED.failures
	`, from)
	if err != nil {
		return 0, fmt.Errorf("refresh daily checks: %w", err)
	}
	stored, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("refresh daily checks: %w", err)
	}
	return int(stored), nil
}

// DeleteDailyChecksBefore deletes up to limit daily check counts of days
// before cutoff's UTC day.
func (s *RetentionStore) DeleteDailyChecksBefore(ctx context.Context, cutoff time.Time, limit int) (int, error) {
	return deleteBatch(ctx, s.db, "delete old daily checks", `
		DELETE FROM monitor_daily_checks
		WHERE (monitor_id, day) IN (
			SELECT monitor_id, day FROM monitor_daily_checks
			WHERE day < ($1::timestamptz AT TIME ZONE 'UTC')::date
			ORDER BY day
			LIMIT $2
		)
	`, cutoff, limit)
}

func utcDay(t time.Time) time.Time {
	t = t.UTC()
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

var _ domain.StatusRepository = (*StatusRepository)(nil)
