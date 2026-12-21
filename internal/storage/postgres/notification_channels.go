package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/askii12/api-observatory/internal/domain"
)

type NotificationChannelRepository struct {
	db *sql.DB
}

func NewNotificationChannelRepository(db *sql.DB) *NotificationChannelRepository {
	return &NotificationChannelRepository{db: db}
}

// channelColumns lists the columns scanChannel reads, in its order. The
// secret is not among them: only the notifier reads it.
const channelColumns = `id, name, type, url, enabled, created_at, updated_at, array_to_json(recipients)::text, array_to_json(tags)::text`

func scanChannel(row rowScanner, channel *domain.NotificationChannel, extra ...any) error {
	var recipients sql.NullString
	var tags string
	dest := append([]any{
		&channel.ID,
		&channel.Name,
		&channel.Type,
		nullStringDest{&channel.URL},
		&channel.Enabled,
		&channel.CreatedAt,
		&channel.UpdatedAt,
		&recipients,
		&tags,
	}, extra...)
	if err := row.Scan(dest...); err != nil {
		return err
	}
	if err := json.Unmarshal([]byte(tags), &channel.Tags); err != nil {
		return fmt.Errorf("decode tags: %w", err)
	}
	return scanRecipients(recipients, &channel.Recipients)
}

// scanRecipients reads recipients selected as a JSON array; null stays nil.
func scanRecipients(raw sql.NullString, recipients *[]string) error {
	*recipients = nil
	if !raw.Valid {
		return nil
	}
	if err := json.Unmarshal([]byte(raw.String), recipients); err != nil {
		return fmt.Errorf("decode recipients: %w", err)
	}
	return nil
}

func (r *NotificationChannelRepository) Create(
	ctx context.Context,
	channel *domain.NotificationChannel,
) error {
	const query = `
		INSERT INTO notification_channels (name, type, url, secret, enabled, recipients, tags)
		VALUES ($1, $2, $3, NULLIF($4, ''), $5, $6, $7)
		RETURNING ` + channelColumns

	err := scanChannel(r.db.QueryRowContext(
		ctx, query,
		channel.Name, channel.Type, channel.URL, channel.Secret, channel.Enabled, recipientsArg(channel.Recipients), tagsArg(channel.Tags),
	), channel)
	if err != nil {
		return fmt.Errorf("create notification channel: %w", err)
	}
	return nil
}

func (r *NotificationChannelRepository) List(
	ctx context.Context,
) ([]domain.NotificationChannel, error) {
	const query = `SELECT ` + channelColumns + `
		FROM notification_channels
		ORDER BY created_at DESC, id DESC`

	rows, err := r.db.QueryContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("list notification channels: %w", err)
	}
	defer rows.Close()

	channels := make([]domain.NotificationChannel, 0)
	for rows.Next() {
		var channel domain.NotificationChannel
		if err := scanChannel(rows, &channel); err != nil {
			return nil, fmt.Errorf("scan notification channel: %w", err)
		}
		channels = append(channels, channel)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate notification channels: %w", err)
	}
	return channels, nil
}

func (r *NotificationChannelRepository) GetByID(
	ctx context.Context,
	id string,
) (*domain.NotificationChannel, error) {
	const query = `SELECT ` + channelColumns + `
		FROM notification_channels
		WHERE id = $1`

	var channel domain.NotificationChannel
	err := scanChannel(r.db.QueryRowContext(ctx, query, id), &channel)
	if errors.Is(err, sql.ErrNoRows) || isInvalidID(err) {
		return nil, fmt.Errorf("notification channel %s: %w", id, domain.ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("get notification channel: %w", err)
	}
	return &channel, nil
}

func (r *NotificationChannelRepository) Update(
	ctx context.Context,
	channel *domain.NotificationChannel,
) error {
	const query = `
		UPDATE notification_channels
		SET
			name = $2,
			type = $3,
			url = $4,
			secret = COALESCE(NULLIF($5, ''), secret),
			enabled = $6,
			recipients = $7,
			tags = $8,
			updated_at = NOW()
		WHERE id = $1
		RETURNING ` + channelColumns

	err := scanChannel(r.db.QueryRowContext(
		ctx, query,
		channel.ID, channel.Name, channel.Type, channel.URL, channel.Secret, channel.Enabled, recipientsArg(channel.Recipients), tagsArg(channel.Tags),
	), channel)
	if errors.Is(err, sql.ErrNoRows) || isInvalidID(err) {
		return fmt.Errorf("notification channel %s: %w", channel.ID, domain.ErrNotFound)
	}
	if err != nil {
		return fmt.Errorf("update notification channel: %w", err)
	}
	return nil
}

func (r *NotificationChannelRepository) Delete(ctx context.Context, id string) error {
	result, err := r.db.ExecContext(ctx, `DELETE FROM notification_channels WHERE id = $1`, id)
	if isInvalidID(err) {
		return fmt.Errorf("notification channel %s: %w", id, domain.ErrNotFound)
	}
	if err != nil {
		return fmt.Errorf("delete notification channel: %w", err)
	}

	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return fmt.Errorf("notification channel %s: %w", id, domain.ErrNotFound)
	}
	return nil
}

// GetForDelivery returns the channel with its secret, for sending a test
// event. Only delivery code calls it; the API never returns the secret.
func (r *NotificationChannelRepository) GetForDelivery(
	ctx context.Context,
	id string,
) (*domain.NotificationChannel, error) {
	const query = `SELECT ` + channelColumns + `, secret
		FROM notification_channels
		WHERE id = $1`

	var channel domain.NotificationChannel
	var secret sql.NullString
	err := scanChannel(r.db.QueryRowContext(ctx, query, id), &channel, &secret)
	channel.Secret = secret.String
	if errors.Is(err, sql.ErrNoRows) || isInvalidID(err) {
		return nil, fmt.Errorf("notification channel %s: %w", id, domain.ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("get notification channel for delivery: %w", err)
	}
	return &channel, nil
}

// recipientsArg passes recipients as a text[] parameter; nil is NULL.
func recipientsArg(recipients []string) any {
	if recipients == nil {
		return nil
	}
	return recipients
}
