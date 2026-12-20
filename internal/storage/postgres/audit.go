package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/askii12/api-observatory/internal/domain"
)

// AuditRepository stores the audit log (ADR-0020).
type AuditRepository struct {
	db *sql.DB
}

func NewAuditRepository(db *sql.DB) *AuditRepository {
	return &AuditRepository{db: db}
}

const auditColumns = `id, occurred_at, actor, actor_key_id, actor_key_name, action,
	target_type, target_id, target_name, array_to_json(fields)::text, request_id`

func (r *AuditRepository) Record(ctx context.Context, event *domain.AuditEvent) error {
	fields := event.Fields
	if fields == nil {
		fields = []string{}
	}
	const query = `
		INSERT INTO audit_events (
			occurred_at, actor, actor_key_id, actor_key_name, action,
			target_type, target_id, target_name, fields, request_id
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		RETURNING id`
	err := r.db.QueryRowContext(ctx, query,
		event.OccurredAt, event.Actor, event.ActorKeyID, event.ActorKeyName, event.Action,
		event.TargetType, event.TargetID, event.TargetName, fields, event.RequestID,
	).Scan(&event.ID)
	if err != nil {
		return fmt.Errorf("record audit event: %w", err)
	}
	event.Fields = fields
	return nil
}

func (r *AuditRepository) List(ctx context.Context, filter domain.AuditFilter) ([]domain.AuditEvent, error) {
	var conditions []string
	var args []any
	add := func(condition string, value any) {
		args = append(args, value)
		conditions = append(conditions, fmt.Sprintf(condition, len(args)))
	}
	if filter.TargetType != "" {
		add("target_type = $%d", string(filter.TargetType))
	}
	if filter.TargetID != "" {
		add("target_id = $%d", filter.TargetID)
	}
	if filter.ActorKeyID != "" {
		add("actor_key_id = $%d", filter.ActorKeyID)
	}
	if filter.Action != "" {
		add("action = $%d", filter.Action)
	}
	if filter.Since != nil {
		add("occurred_at >= $%d", *filter.Since)
	}
	if filter.Until != nil {
		add("occurred_at < $%d", *filter.Until)
	}

	where := ""
	if len(conditions) > 0 {
		where = "WHERE " + strings.Join(conditions, " AND ")
	}
	args = append(args, filter.Limit, filter.Offset)
	query := fmt.Sprintf(`
		SELECT `+auditColumns+`
		FROM audit_events
		%s
		ORDER BY occurred_at DESC, id DESC
		LIMIT $%d OFFSET $%d
	`, where, len(args)-1, len(args))

	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list audit events: %w", err)
	}
	defer rows.Close()

	events := make([]domain.AuditEvent, 0)
	for rows.Next() {
		var event domain.AuditEvent
		var fields string
		if err := rows.Scan(
			&event.ID, &event.OccurredAt, &event.Actor,
			nullStringDest{&event.ActorKeyID}, nullStringDest{&event.ActorKeyName}, &event.Action,
			&event.TargetType, &event.TargetID, &event.TargetName, &fields, nullStringDest{&event.RequestID},
		); err != nil {
			return nil, fmt.Errorf("scan audit event: %w", err)
		}
		event.Fields = []string{}
		if err := json.Unmarshal([]byte(fields), &event.Fields); err != nil {
			return nil, fmt.Errorf("decode audit event fields: %w", err)
		}
		events = append(events, event)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate audit events: %w", err)
	}
	return events, nil
}

// DeleteAuditEventsBefore deletes up to limit audit events older than
// cutoff, oldest first (ADR-0020).
func (s *RetentionStore) DeleteAuditEventsBefore(ctx context.Context, cutoff time.Time, limit int) (int, error) {
	return deleteBatch(ctx, s.db, "delete old audit events", `
		DELETE FROM audit_events
		WHERE id IN (
			SELECT id FROM audit_events
			WHERE occurred_at < $1
			ORDER BY occurred_at
			LIMIT $2
		)
	`, cutoff, limit)
}
