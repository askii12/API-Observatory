package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/askii12/api-observatory/internal/domain"
)

type IncidentRepository struct {
	db *sql.DB
}

func NewIncidentRepository(db *sql.DB) *IncidentRepository {
	return &IncidentRepository{db: db}
}

// List returns incidents matching filter, newest first.
func (r *IncidentRepository) List(
	ctx context.Context,
	filter domain.IncidentFilter,
) ([]domain.Incident, error) {
	var conditions []string
	var args []any

	if filter.MonitorID != "" {
		args = append(args, filter.MonitorID)
		conditions = append(conditions, fmt.Sprintf("monitor_id = $%d", len(args)))
	}
	if filter.Kind != "" {
		args = append(args, string(filter.Kind))
		conditions = append(conditions, fmt.Sprintf("kind = $%d", len(args)))
	}
	if filter.Open != nil {
		if *filter.Open {
			conditions = append(conditions, "resolved_at IS NULL")
		} else {
			conditions = append(conditions, "resolved_at IS NOT NULL")
		}
	}

	where := ""
	if len(conditions) > 0 {
		where = "WHERE " + strings.Join(conditions, " AND ")
	}

	args = append(args, filter.Limit, filter.Offset)
	query := fmt.Sprintf(`
		SELECT id, monitor_id, kind, opened_at, resolved_at, failure_count, last_error
		FROM incidents
		%s
		ORDER BY opened_at DESC, id DESC
		LIMIT $%d OFFSET $%d
	`, where, len(args)-1, len(args))

	rows, err := r.db.QueryContext(ctx, query, args...)
	if isInvalidID(err) {
		return nil, fmt.Errorf("monitor %s: %w", filter.MonitorID, domain.ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("list incidents: %w", err)
	}
	defer rows.Close()

	incidents := make([]domain.Incident, 0)
	for rows.Next() {
		var incident domain.Incident
		var resolvedAt sql.NullTime
		var lastError sql.NullString

		if err := rows.Scan(
			&incident.ID,
			&incident.MonitorID,
			&incident.Kind,
			&incident.OpenedAt,
			&resolvedAt,
			&incident.FailureCount,
			&lastError,
		); err != nil {
			return nil, fmt.Errorf("scan incident: %w", err)
		}

		if resolvedAt.Valid {
			incident.ResolvedAt = &resolvedAt.Time
		}
		if lastError.Valid {
			incident.LastError = &lastError.String
		}
		incidents = append(incidents, incident)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate incidents: %w", err)
	}

	return incidents, nil
}
