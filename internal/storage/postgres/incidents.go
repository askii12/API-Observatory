package postgres

import (
	"context"
	"database/sql"
	"errors"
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
		summary, summary_model, summary_created_at,
		acknowledged_at, acknowledged_by_key_id, acknowledged_by_name, reminded_at, reminder_count`

func scanIncident(row rowScanner, incident *domain.Incident) error {
	var (
		resolvedAt, summaryAt, ackAt, remindedAt sql.NullTime
		lastError, summary, summaryBy            sql.NullString
		ackKeyID, ackName                        sql.NullString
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
		&ackAt,
		&ackKeyID,
		&ackName,
		&remindedAt,
		&incident.ReminderCount,
	); err != nil {
		return err
	}
	incident.ResolvedAt = nullTime(resolvedAt)
	incident.LastError = nullString(lastError)
	incident.Summary = nullString(summary)
	incident.SummaryModel = nullString(summaryBy)
	incident.SummaryCreatedAt = nullTime(summaryAt)
	incident.AcknowledgedAt = nullTime(ackAt)
	incident.AcknowledgedBy = nil
	if ackKeyID.Valid {
		incident.AcknowledgedBy = &domain.IncidentAcknowledger{KeyID: ackKeyID.String, Name: ackName.String}
	}
	incident.RemindedAt = nullTime(remindedAt)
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

// Acknowledge records who took an open incident (ADR-0023). The update
// only touches an open, unacknowledged incident; when it changes nothing,
// a read tells already acknowledged from resolved and missing.
func (r *IncidentRepository) Acknowledge(ctx context.Context, id string, by domain.IncidentAcknowledger, at time.Time) (*domain.Incident, bool, error) {
	var incident domain.Incident
	err := scanIncident(r.db.QueryRowContext(ctx, `
		UPDATE incidents
		SET acknowledged_at = $2, acknowledged_by_key_id = $3, acknowledged_by_name = $4
		WHERE id = $1 AND resolved_at IS NULL AND acknowledged_at IS NULL
		RETURNING `+incidentColumns,
		id, at, by.KeyID, by.Name,
	), &incident)
	if err == nil {
		return &incident, true, nil
	}
	if !errors.Is(err, sql.ErrNoRows) && !isInvalidID(err) {
		return nil, false, fmt.Errorf("acknowledge incident: %w", err)
	}
	if isInvalidID(err) {
		return nil, false, fmt.Errorf("incident %s: %w", id, domain.ErrNotFound)
	}

	err = scanIncident(r.db.QueryRowContext(ctx, `SELECT `+incidentColumns+` FROM incidents WHERE id = $1`, id), &incident)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil, false, fmt.Errorf("incident %s: %w", id, domain.ErrNotFound)
	case err != nil:
		return nil, false, fmt.Errorf("get incident: %w", err)
	case incident.ResolvedAt != nil:
		return nil, false, domain.ErrIncidentResolved
	}
	return &incident, false, nil
}
