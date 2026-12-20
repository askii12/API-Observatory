package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/askii12/api-observatory/internal/domain"
)

// MaintenanceRepository stores maintenance windows (ADR-0016).
type MaintenanceRepository struct {
	db *sql.DB
}

func NewMaintenanceRepository(db *sql.DB) *MaintenanceRepository {
	return &MaintenanceRepository{db: db}
}

// maintenanceColumns lists the columns scanMaintenance reads, in its order;
// the window's table is aliased w.
const maintenanceColumns = `w.id, w.title, w.starts_at, w.ends_at, w.created_at, w.updated_at,
	COALESCE((
		SELECT json_agg(wm.monitor_id ORDER BY wm.monitor_id)::text
		FROM maintenance_window_monitors AS wm
		WHERE wm.window_id = w.id
	), '[]')`

// inMaintenanceSQL is true when monitor $1 is in maintenance at $2.
const inMaintenanceSQL = `EXISTS (
	SELECT 1
	FROM maintenance_window_monitors AS wm
	JOIN maintenance_windows AS w ON w.id = wm.window_id
	WHERE wm.monitor_id = $1 AND w.starts_at <= $2 AND w.ends_at > $2
)`

func scanMaintenance(row rowScanner, window *domain.MaintenanceWindow) error {
	var monitorIDs string
	if err := row.Scan(
		&window.ID,
		&window.Title,
		&window.StartsAt,
		&window.EndsAt,
		&window.CreatedAt,
		&window.UpdatedAt,
		&monitorIDs,
	); err != nil {
		return err
	}
	window.StartsAt = window.StartsAt.UTC()
	window.EndsAt = window.EndsAt.UTC()
	if err := json.Unmarshal([]byte(monitorIDs), &window.MonitorIDs); err != nil {
		return fmt.Errorf("decode monitor IDs: %w", err)
	}
	return nil
}

// Create stores a new window with its monitors in one transaction.
func (r *MaintenanceRepository) Create(ctx context.Context, window *domain.MaintenanceWindow) error {
	return r.write(ctx, window, "create maintenance window", func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `
			INSERT INTO maintenance_windows (title, starts_at, ends_at)
			VALUES ($1, $2, $3)
			RETURNING id
		`, window.Title, window.StartsAt, window.EndsAt).Scan(&window.ID)
	})
}

// Update replaces a window's fields and monitors in one transaction.
func (r *MaintenanceRepository) Update(ctx context.Context, window *domain.MaintenanceWindow) error {
	return r.write(ctx, window, "update maintenance window", func(tx *sql.Tx) error {
		var id string
		err := tx.QueryRowContext(ctx, `
			UPDATE maintenance_windows
			SET title = $2, starts_at = $3, ends_at = $4, updated_at = NOW()
			WHERE id = $1
			RETURNING id
		`, window.ID, window.Title, window.StartsAt, window.EndsAt).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) || isInvalidID(err) {
			return fmt.Errorf("maintenance window %s: %w", window.ID, domain.ErrNotFound)
		}
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM maintenance_window_monitors WHERE window_id = $1`, window.ID)
		return err
	})
}

// write runs save, which stores the window row and sets its ID, then stores
// its monitors and reads the window back, all in one transaction.
func (r *MaintenanceRepository) write(
	ctx context.Context,
	window *domain.MaintenanceWindow,
	action string,
	save func(tx *sql.Tx) error,
) (err error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("%s: begin: %w", action, err)
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()

	if err = save(tx); err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return err
		}
		return fmt.Errorf("%s: %w", action, err)
	}

	_, err = tx.ExecContext(ctx, `
		INSERT INTO maintenance_window_monitors (window_id, monitor_id)
		SELECT $1, unnest($2::uuid[])
	`, window.ID, window.MonitorIDs)
	if isForeignKeyViolation(err) || isInvalidID(err) {
		return fmt.Errorf("%s: %w", action, domain.ErrUnknownMonitor)
	}
	if err != nil {
		return fmt.Errorf("%s: store monitors: %w", action, err)
	}

	err = scanMaintenance(tx.QueryRowContext(ctx, `
		SELECT `+maintenanceColumns+` FROM maintenance_windows AS w WHERE w.id = $1
	`, window.ID), window)
	if err != nil {
		return fmt.Errorf("%s: read back: %w", action, err)
	}

	if err = tx.Commit(); err != nil {
		return fmt.Errorf("%s: commit: %w", action, err)
	}
	return nil
}

// List returns the windows matching the filter, latest start first.
func (r *MaintenanceRepository) List(ctx context.Context, filter domain.MaintenanceFilter) ([]domain.MaintenanceWindow, error) {
	query := `SELECT ` + maintenanceColumns + ` FROM maintenance_windows AS w WHERE TRUE`
	args := []any{filter.Now}
	switch filter.State {
	case domain.MaintenanceUpcoming:
		query += ` AND w.starts_at > $1`
	case domain.MaintenanceActive:
		query += ` AND w.starts_at <= $1 AND w.ends_at > $1`
	case domain.MaintenanceEnded:
		query += ` AND w.ends_at <= $1`
	default:
		query += ` AND $1::timestamptz IS NOT NULL`
	}
	if filter.MonitorID != "" {
		args = append(args, filter.MonitorID)
		query += fmt.Sprintf(` AND EXISTS (
			SELECT 1 FROM maintenance_window_monitors AS f
			WHERE f.window_id = w.id AND f.monitor_id = $%d
		)`, len(args))
	}
	args = append(args, filter.Limit, filter.Offset)
	query += fmt.Sprintf(` ORDER BY w.starts_at DESC, w.id DESC LIMIT $%d OFFSET $%d`, len(args)-1, len(args))

	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list maintenance windows: %w", err)
	}
	defer rows.Close()

	windows := make([]domain.MaintenanceWindow, 0)
	for rows.Next() {
		var window domain.MaintenanceWindow
		if err := scanMaintenance(rows, &window); err != nil {
			return nil, fmt.Errorf("scan maintenance window: %w", err)
		}
		windows = append(windows, window)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list maintenance windows: %w", err)
	}
	return windows, nil
}

func (r *MaintenanceRepository) GetByID(ctx context.Context, id string) (*domain.MaintenanceWindow, error) {
	var window domain.MaintenanceWindow
	err := scanMaintenance(r.db.QueryRowContext(ctx, `
		SELECT `+maintenanceColumns+` FROM maintenance_windows AS w WHERE w.id = $1
	`, id), &window)
	if errors.Is(err, sql.ErrNoRows) || isInvalidID(err) {
		return nil, fmt.Errorf("maintenance window %s: %w", id, domain.ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("get maintenance window: %w", err)
	}
	return &window, nil
}

func (r *MaintenanceRepository) Delete(ctx context.Context, id string) error {
	result, err := r.db.ExecContext(ctx, `DELETE FROM maintenance_windows WHERE id = $1`, id)
	if isInvalidID(err) {
		return fmt.Errorf("maintenance window %s: %w", id, domain.ErrNotFound)
	}
	if err != nil {
		return fmt.Errorf("delete maintenance window: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("delete maintenance window: %w", err)
	}
	if affected == 0 {
		return fmt.Errorf("maintenance window %s: %w", id, domain.ErrNotFound)
	}
	return nil
}

// DeleteMaintenanceEndedBefore deletes up to limit windows that ended before
// cutoff, with their monitor rows (ADR-0016).
func (s *RetentionStore) DeleteMaintenanceEndedBefore(ctx context.Context, cutoff time.Time, limit int) (int, error) {
	return deleteBatch(ctx, s.db, "delete old maintenance windows", `
		DELETE FROM maintenance_windows
		WHERE id IN (
			SELECT id FROM maintenance_windows
			WHERE ends_at < $1
			ORDER BY ends_at
			LIMIT $2
		)
	`, cutoff, limit)
}

var _ domain.MaintenanceRepository = (*MaintenanceRepository)(nil)
