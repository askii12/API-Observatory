package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/askii12/api-observatory/internal/domain"
)

// NotificationOutbox claims and settles notifications for delivery
// (ADR-0004). The lease works like the monitor lease (ADR-0002).
type NotificationOutbox struct {
	db *sql.DB
}

func NewNotificationOutbox(db *sql.DB) *NotificationOutbox {
	return &NotificationOutbox{db: db}
}

// ClaimDue leases up to limit pending notifications whose next attempt is
// due. Notifications to a disabled channel are not claimed: they wait, and
// are delivered if the channel is enabled again.
func (o *NotificationOutbox) ClaimDue(
	ctx context.Context,
	workerID string,
	limit int,
	leaseDuration time.Duration,
) ([]domain.NotificationDelivery, error) {
	workerID = strings.TrimSpace(workerID)
	if workerID == "" {
		return nil, fmt.Errorf("worker ID must not be empty")
	}
	if limit <= 0 {
		return nil, fmt.Errorf("limit must be positive")
	}
	if leaseDuration < time.Microsecond {
		return nil, fmt.Errorf("lease duration must be at least one microsecond")
	}

	// EXISTS rather than a join keeps FOR UPDATE off the channel rows.
	const query = `
		WITH due AS (
			SELECT id
			FROM notifications AS n
			WHERE status = 'pending'
			  AND next_attempt_at <= NOW()
			  AND (lease_expires_at IS NULL OR lease_expires_at <= NOW())
			  AND EXISTS (
				  SELECT 1 FROM notification_channels AS c
				  WHERE c.id = n.channel_id AND c.enabled
			  )
			ORDER BY next_attempt_at ASC, id ASC
			LIMIT $1
			FOR UPDATE SKIP LOCKED
		),
		claimed AS (
			UPDATE notifications AS n
			SET
				lease_owner = $2,
				lease_expires_at = NOW() + ($3 * INTERVAL '1 microsecond')
			FROM due
			WHERE n.id = due.id
			RETURNING n.id, n.event, n.attempts, n.channel_id, n.incident_id, n.next_attempt_at, n.sequence, n.created_at
		)
		SELECT
			claimed.id, claimed.event, claimed.attempts, claimed.sequence, claimed.created_at,
			c.id, c.type, COALESCE(c.url, ''), COALESCE(c.secret, ''), array_to_json(c.recipients)::text,
			i.id, i.monitor_id, i.kind, i.opened_at, i.resolved_at, i.failure_count, i.last_error,
			m.name
		FROM claimed
		JOIN notification_channels AS c ON c.id = claimed.channel_id
		JOIN incidents AS i ON i.id = claimed.incident_id
		JOIN monitors AS m ON m.id = i.monitor_id
		ORDER BY claimed.next_attempt_at ASC, claimed.id ASC
	`

	rows, err := o.db.QueryContext(ctx, query, limit, workerID, leaseDuration.Microseconds())
	if err != nil {
		return nil, fmt.Errorf("claim due notifications: %w", err)
	}
	defer rows.Close()

	deliveries := make([]domain.NotificationDelivery, 0)
	for rows.Next() {
		var d domain.NotificationDelivery
		var resolvedAt sql.NullTime
		var lastError sql.NullString
		var recipients sql.NullString

		if err := rows.Scan(
			&d.ID, &d.Event, &d.Attempts, &d.Sequence, &d.QueuedAt,
			&d.ChannelID, &d.ChannelType, &d.ChannelURL, &d.ChannelSecret, &recipients,
			&d.Incident.ID, &d.Incident.MonitorID, &d.Incident.Kind, &d.Incident.OpenedAt, &resolvedAt,
			&d.Incident.FailureCount, &lastError,
			&d.MonitorName,
		); err != nil {
			return nil, fmt.Errorf("scan claimed notification: %w", err)
		}
		if err := scanRecipients(recipients, &d.Recipients); err != nil {
			return nil, err
		}
		if resolvedAt.Valid {
			d.Incident.ResolvedAt = &resolvedAt.Time
		}
		if lastError.Valid {
			d.Incident.LastError = &lastError.String
		}
		deliveries = append(deliveries, d)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate claimed notifications: %w", err)
	}

	return deliveries, nil
}

// MarkSent records a successful delivery. Unlike a monitor, a notification
// is settled even if its lease has expired, as long as no other worker has
// claimed it since: the receiver has it, and resending only makes a
// duplicate.
func (o *NotificationOutbox) MarkSent(ctx context.Context, id, workerID string) error {
	return o.settle(ctx, "mark notification sent", `
		UPDATE notifications
		SET status = 'sent', attempts = attempts + 1, sent_at = NOW(), last_error = NULL,
			lease_owner = NULL, lease_expires_at = NULL
		WHERE id = $1 AND lease_owner = $2 AND status = 'pending'
	`, id, workerID)
}

func (o *NotificationOutbox) MarkRetry(
	ctx context.Context,
	id, workerID string,
	retryAfter time.Duration,
	lastError string,
) error {
	if retryAfter < time.Microsecond {
		return fmt.Errorf("retry delay must be at least one microsecond")
	}
	return o.settle(ctx, "schedule notification retry", `
		UPDATE notifications
		SET attempts = attempts + 1,
			next_attempt_at = NOW() + ($3 * INTERVAL '1 microsecond'),
			last_error = $4,
			lease_owner = NULL, lease_expires_at = NULL
		WHERE id = $1 AND lease_owner = $2 AND status = 'pending'
	`, id, workerID, retryAfter.Microseconds(), lastError)
}

func (o *NotificationOutbox) MarkFailed(ctx context.Context, id, workerID, lastError string) error {
	return o.settle(ctx, "mark notification failed", `
		UPDATE notifications
		SET status = 'failed', attempts = attempts + 1, last_error = $3,
			lease_owner = NULL, lease_expires_at = NULL
		WHERE id = $1 AND lease_owner = $2 AND status = 'pending'
	`, id, workerID, lastError)
}

func (o *NotificationOutbox) settle(ctx context.Context, action, query string, args ...any) error {
	result, err := o.db.ExecContext(ctx, query, args...)
	if isInvalidID(err) {
		return fmt.Errorf("%s %v: %w", action, args[0], domain.ErrLeaseLost)
	}
	if err != nil {
		return fmt.Errorf("%s: %w", action, err)
	}

	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("%s: %w", action, err)
	}
	if affected == 0 {
		return fmt.Errorf("%s %v, worker %v: %w", action, args[0], args[1], domain.ErrLeaseLost)
	}
	return nil
}
