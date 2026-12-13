package postgres

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"time"
)

// RetentionStore deletes data past its retention (ADR-0005).
type RetentionStore struct {
	db *sql.DB
}

func NewRetentionStore(db *sql.DB) *RetentionStore {
	return &RetentionStore{db: db}
}

// retentionLockKey identifies the pruner's advisory lock. Any constant
// works as long as nothing else in the database uses it.
const retentionLockKey int64 = 0x0b5e_7e7e_0005

// TryLock takes the pruner lock if no other session holds it. The lock
// belongs to one pinned connection, so it is released by unlock or, if the
// process dies, when PostgreSQL drops that connection. ok is false when
// another worker holds it.
func (s *RetentionStore) TryLock(ctx context.Context) (unlock func(), ok bool, err error) {
	return tryAdvisoryLock(ctx, s.db, retentionLockKey)
}

// tryAdvisoryLock takes a session-level advisory lock on a pinned
// connection; see RetentionStore.TryLock.
func tryAdvisoryLock(ctx context.Context, db *sql.DB, key int64) (unlock func(), ok bool, err error) {
	conn, err := db.Conn(ctx)
	if err != nil {
		return nil, false, fmt.Errorf("pin connection for advisory lock: %w", err)
	}

	if err := conn.QueryRowContext(ctx, `SELECT pg_try_advisory_lock($1)`, key).Scan(&ok); err != nil {
		_ = conn.Close()
		return nil, false, fmt.Errorf("take advisory lock %d: %w", key, err)
	}
	if !ok {
		_ = conn.Close()
		return nil, false, nil
	}

	return func() {
		// Its own deadline: unlock also runs when ctx is already cancelled.
		unlockCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := conn.ExecContext(unlockCtx, `SELECT pg_advisory_unlock($1)`, key); err != nil {
			// Discard the connection so the pool cannot reuse a session that
			// still holds the lock.
			_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		}
		_ = conn.Close()
	}, true, nil
}

// DeleteProbeResultsBefore deletes up to limit probe results checked before
// cutoff, oldest first, and returns how many it deleted (ADR-0005). Callers
// repeat it until it returns fewer than limit; each call is one short
// transaction served by idx_probe_results_checked_at.
func (s *RetentionStore) DeleteProbeResultsBefore(ctx context.Context, cutoff time.Time, limit int) (int, error) {
	return deleteBatch(ctx, s.db, "delete old probe results", `
		DELETE FROM probe_results
		WHERE id IN (
			SELECT id FROM probe_results
			WHERE checked_at < $1
			ORDER BY checked_at
			LIMIT $2
		)
	`, cutoff, limit)
}

// DeleteSettledNotificationsBefore deletes up to limit sent or failed
// notifications created before cutoff; pending ones are never deleted.
func (s *RetentionStore) DeleteSettledNotificationsBefore(ctx context.Context, cutoff time.Time, limit int) (int, error) {
	return deleteBatch(ctx, s.db, "delete old notifications", `
		DELETE FROM notifications
		WHERE id IN (
			SELECT id FROM notifications
			WHERE status IN ('sent', 'failed') AND created_at < $1
			LIMIT $2
		)
	`, cutoff, limit)
}

func deleteBatch(ctx context.Context, db *sql.DB, action, query string, cutoff time.Time, limit int) (int, error) {
	if limit <= 0 {
		return 0, fmt.Errorf("%s: limit must be positive", action)
	}
	result, err := db.ExecContext(ctx, query, cutoff, limit)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", action, err)
	}
	deleted, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("%s: %w", action, err)
	}
	return int(deleted), nil
}

// DeleteLocationsInactiveSince deletes up to limit schedules of locations
// whose workers were last seen before cutoff, or never (ADR-0011). Once a
// batch comes back short, it also deletes those locations.
func (s *RetentionStore) DeleteLocationsInactiveSince(ctx context.Context, cutoff time.Time, limit int) (int, error) {
	deleted, err := deleteBatch(ctx, s.db, "delete schedules of inactive locations", `
		DELETE FROM monitor_locations
		WHERE (monitor_id, location) IN (
			SELECT ml.monitor_id, ml.location
			FROM monitor_locations AS ml
			WHERE NOT EXISTS (
				SELECT 1 FROM worker_locations AS wl
				WHERE wl.location = ml.location AND wl.last_seen_at >= $1
			)
			LIMIT $2
		)
	`, cutoff, limit)
	if err != nil || deleted == limit {
		return deleted, err
	}
	if _, err := s.db.ExecContext(ctx, `
		DELETE FROM worker_locations AS wl
		WHERE wl.last_seen_at < $1
		  AND NOT EXISTS (SELECT 1 FROM monitor_locations AS ml WHERE ml.location = wl.location)
	`, cutoff); err != nil {
		return deleted, fmt.Errorf("delete inactive locations: %w", err)
	}
	return deleted, nil
}
