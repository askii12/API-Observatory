package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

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
		SELECT `+incidentColumns+`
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
		if err := scanIncident(rows, &incident); err != nil {
			return nil, fmt.Errorf("scan incident: %w", err)
		}
		incidents = append(incidents, incident)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate incidents: %w", err)
	}

	return incidents, nil
}

// incidentColumns lists the columns scanIncident reads, in its order.
const incidentColumns = `id, monitor_id, kind, opened_at, resolved_at, failure_count, last_error,
		summary, summary_model, summary_created_at`

func scanIncident(row rowScanner, incident *domain.Incident) error {
	var (
		resolvedAt, summaryAt         sql.NullTime
		lastError, summary, summaryBy sql.NullString
	)
	if err := row.Scan(
		&incident.ID,
		&incident.MonitorID,
		&incident.Kind,
		&incident.OpenedAt,
		&resolvedAt,
		&incident.FailureCount,
		&lastError,
		&summary,
		&summaryBy,
		&summaryAt,
	); err != nil {
		return err
	}
	incident.ResolvedAt = nullTime(resolvedAt)
	incident.LastError = nullString(lastError)
	incident.Summary = nullString(summary)
	incident.SummaryModel = nullString(summaryBy)
	incident.SummaryCreatedAt = nullTime(summaryAt)
	return nil
}

func nullTime(t sql.NullTime) *time.Time {
	if !t.Valid {
		return nil
	}
	return &t.Time
}

func nullString(s sql.NullString) *string {
	if !s.Valid {
		return nil
	}
	return &s.String
}
