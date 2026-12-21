package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/askii12/api-observatory/internal/domain"
)

// RuleStore is the database side of the worker's rule loop: SLO burn rates
// (ADR-0009) and latency anomalies (ADR-0010, anomaly.go).
type RuleStore struct {
	db *sql.DB
}

func NewRuleStore(db *sql.DB) *RuleStore {
	return &RuleStore{db: db}
}

// ruleLockKey identifies the rule loop's advisory lock.
const ruleLockKey int64 = 0x0b5e_7e7e_0009

// TryLock takes the rule loop's lock; ok is false if another worker
// holds it. See RetentionStore.TryLock.
func (s *RuleStore) TryLock(ctx context.Context) (unlock func(), ok bool, err error) {
	return tryAdvisoryLock(ctx, s.db, ruleLockKey)
}

// ListCandidates returns the monitors to evaluate at now, with their checks
// in each level's windows ending at now: monitors with an SLO and alerts, and
// monitors with an open burn-rate incident (which may need resolving). One
// query counts all windows, through the (monitor_id, checked_at) index.
func (s *RuleStore) ListBurnCandidates(ctx context.Context, now time.Time) ([]domain.BurnCandidate, error) {
	args := []any{now, domain.MaxBurnWindow.Seconds()}
	columns := ""
	for _, level := range domain.BurnLevels {
		args = append(args, level.LongWindow.Seconds(), level.ShortWindow.Seconds())
		long, short := len(args)-1, len(args)
		// The short window stretches to three intervals, capped at the long
		// one: domain.BurnLevel.ShortWindowFor.
		shortStart := fmt.Sprintf("$1::timestamptz - make_interval(secs => LEAST($%d, GREATEST($%d, 3 * m.interval_seconds)))", long, short)
		longStart := fmt.Sprintf("$1::timestamptz - make_interval(secs => $%d)", long)
		columns += fmt.Sprintf(`,
			COUNT(*) FILTER (WHERE r.checked_at >= %[1]s),
			COUNT(*) FILTER (WHERE r.checked_at >= %[1]s AND r.status = 'failure'),
			COUNT(*) FILTER (WHERE r.checked_at >= %[2]s),
			COUNT(*) FILTER (WHERE r.checked_at >= %[2]s AND r.status = 'failure')`, longStart, shortStart)
	}

	query := `
		SELECT m.id, m.slo_target, m.alerts_enabled, m.interval_seconds` + columns + `
		FROM monitors AS m
		LEFT JOIN probe_results AS r
			ON r.monitor_id = m.id
			AND r.checked_at >= $1::timestamptz - make_interval(secs => $2)
			AND r.checked_at < $1::timestamptz
			AND NOT r.maintenance
		WHERE (m.slo_target IS NOT NULL AND m.alerts_enabled)
		   OR EXISTS (
				SELECT 1 FROM incidents AS i
				WHERE i.monitor_id = m.id AND i.resolved_at IS NULL AND i.kind <> 'down'
		   )
		GROUP BY m.id`

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("count checks for burn rates: %w", err)
	}
	defer rows.Close()

	candidates := make([]domain.BurnCandidate, 0)
	index := map[string]int{}
	for rows.Next() {
		c := domain.BurnCandidate{Counts: make([]domain.BurnCounts, len(domain.BurnLevels)), Open: map[domain.IncidentKind]bool{}}
		var target sql.NullFloat64
		dest := []any{&c.MonitorID, &target, &c.AlertsEnabled, &c.IntervalSeconds}
		for i := range c.Counts {
			dest = append(dest, &c.Counts[i].Long.Total, &c.Counts[i].Long.Failed, &c.Counts[i].Short.Total, &c.Counts[i].Short.Failed)
		}
		if err := rows.Scan(dest...); err != nil {
			return nil, fmt.Errorf("scan burn-rate candidate: %w", err)
		}
		if target.Valid {
			c.SLOTarget = &target.Float64
		}
		index[c.MonitorID] = len(candidates)
		candidates = append(candidates, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate burn-rate candidates: %w", err)
	}

	open, err := s.db.QueryContext(ctx, `
		SELECT monitor_id, kind FROM incidents
		WHERE resolved_at IS NULL AND kind <> 'down'`)
	if err != nil {
		return nil, fmt.Errorf("list open burn-rate incidents: %w", err)
	}
	defer open.Close()
	for open.Next() {
		var monitorID string
		var kind domain.IncidentKind
		if err := open.Scan(&monitorID, &kind); err != nil {
			return nil, fmt.Errorf("scan open burn-rate incident: %w", err)
		}
		// An incident opened after the first query belongs to the next round.
		if i, ok := index[monitorID]; ok {
			candidates[i].Open[kind] = true
		}
	}
	if err := open.Err(); err != nil {
		return nil, fmt.Errorf("iterate open burn-rate incidents: %w", err)
	}

	return candidates, nil
}

// Apply opens or resolves a rule incident (burn rate or latency anomaly) at
// the given time and queues its notifications, in one transaction that locks
// the monitor row like ProbeResultRepository.Record. It re-checks the
// incident under the lock: opening when one is already open, or resolving
// when none is, changes nothing, and so does opening while the monitor is in
// maintenance, which is reported as Suppressed. It returns ErrNotFound if the
// monitor no longer exists.
func (s *RuleStore) Apply(ctx context.Context, d domain.RuleDecision, at time.Time) (change domain.IncidentChange, err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return domain.IncidentChange{}, fmt.Errorf("begin rule transaction: %w", err)
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()

	var inMaintenance bool
	err = tx.QueryRowContext(ctx, `SELECT `+inMaintenanceSQL+` FROM monitors WHERE id = $1 FOR UPDATE`, d.MonitorID, at).Scan(&inMaintenance)
	if errors.Is(err, sql.ErrNoRows) || isInvalidID(err) {
		return domain.IncidentChange{}, fmt.Errorf("apply %s rule: monitor %s: %w", d.Kind, d.MonitorID, domain.ErrNotFound)
	}
	if err != nil {
		return domain.IncidentChange{}, fmt.Errorf("lock monitor: %w", err)
	}

	var openID sql.NullString
	err = tx.QueryRowContext(ctx, `
		SELECT id FROM incidents
		WHERE monitor_id = $1 AND kind = $2 AND resolved_at IS NULL
	`, d.MonitorID, string(d.Kind)).Scan(&openID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return domain.IncidentChange{}, fmt.Errorf("find open %s incident: %w", d.Kind, err)
	}

	switch {
	case d.Transition == domain.IncidentOpened && !openID.Valid && inMaintenance:
		// No incident opens in a maintenance window (ADR-0016).
		_ = tx.Rollback()
		return domain.IncidentChange{Suppressed: true}, nil
	case d.Transition == domain.IncidentOpened && !openID.Valid:
		err = tx.QueryRowContext(ctx, `
			INSERT INTO incidents (monitor_id, kind, opened_at, failure_count, last_error)
			VALUES ($1, $2, $3, $4, $5)
			RETURNING id
		`, d.MonitorID, string(d.Kind), at, d.FailureCount, d.Description).Scan(&change.IncidentID)
		if err != nil {
			return domain.IncidentChange{}, fmt.Errorf("open %s incident: %w", d.Kind, err)
		}
	case d.Transition == domain.IncidentResolved && openID.Valid:
		change.IncidentID = openID.String
		if _, err = tx.ExecContext(ctx, `
			UPDATE incidents SET resolved_at = GREATEST(opened_at, $2) WHERE id = $1
		`, change.IncidentID, at); err != nil {
			return domain.IncidentChange{}, fmt.Errorf("resolve %s incident: %w", d.Kind, err)
		}
	default:
		_ = tx.Rollback()
		return domain.IncidentChange{}, nil
	}

	change.Transition = d.Transition
	if change.Notifications, err = queueNotifications(ctx, tx, change.IncidentID, d.Transition); err != nil {
		return domain.IncidentChange{}, err
	}
	if err = tx.Commit(); err != nil {
		return domain.IncidentChange{}, fmt.Errorf("commit rule transaction: %w", err)
	}
	return change, nil
}

// QueueReminders queues a reminder for every open, unacknowledged down
// incident whose monitor has reminders on and alerts on, is not in an
// active maintenance window, and whose last reminder (or opening) is at
// least reminder_minutes before now (ADR-0023). One statement: the
// incidents are counted, and each gets one outbox row per enabled channel
// numbered by its new reminder_count, for the channels that receive the
// incident by tags (ADR-0024). It returns how many incidents were
// reminded and how many notifications were queued.
func (s *RuleStore) QueueReminders(ctx context.Context, now time.Time) (incidents, notifications int, err error) {
	err = s.db.QueryRowContext(ctx, `
		WITH due AS (
			SELECT i.id
			FROM incidents AS i
			JOIN monitors AS m ON m.id = i.monitor_id
			WHERE i.kind = 'down'
			  AND i.resolved_at IS NULL
			  AND i.acknowledged_at IS NULL
			  AND m.alerts_enabled
			  AND m.reminder_minutes > 0
			  AND COALESCE(i.reminded_at, i.opened_at) + make_interval(mins => m.reminder_minutes) <= $1
			  AND NOT EXISTS (
				SELECT 1
				FROM maintenance_window_monitors AS wm
				JOIN maintenance_windows AS w ON w.id = wm.window_id
				WHERE wm.monitor_id = m.id AND w.starts_at <= $1 AND w.ends_at > $1
			  )
			FOR UPDATE OF i SKIP LOCKED
		), reminded AS (
			UPDATE incidents AS i
			SET reminded_at = $1, reminder_count = i.reminder_count + 1
			FROM due
			WHERE i.id = due.id
			RETURNING i.id, i.monitor_id, i.reminder_count
		), queued AS (
			INSERT INTO notifications (incident_id, channel_id, event, sequence)
			SELECT r.id, c.id, 'reminder', r.reminder_count
			FROM reminded AS r
			JOIN monitors AS m ON m.id = r.monitor_id
			JOIN notification_channels AS c
			  ON c.enabled AND (cardinality(c.tags) = 0 OR c.tags && m.tags)
			RETURNING 1
		)
		SELECT (SELECT COUNT(*) FROM reminded), (SELECT COUNT(*) FROM queued)
	`, now).Scan(&incidents, &notifications)
	if err != nil {
		return 0, 0, fmt.Errorf("queue reminders: %w", err)
	}
	return incidents, notifications, nil
}
