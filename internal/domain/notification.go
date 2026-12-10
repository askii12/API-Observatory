package domain

import (
	"context"
	"time"
)

type ChannelType string

const ChannelTypeWebhook ChannelType = "webhook"

// Limits for NotificationChannel.Secret, enforced by the API and by a
// database CHECK.
const (
	MinChannelSecretLength = 16
	MaxChannelSecretLength = 256
)

// NotificationChannel is where incident notifications are delivered. In M4
// every enabled channel receives every incident (ADR-0004).
type NotificationChannel struct {
	ID   string      `json:"id"`
	Name string      `json:"name"`
	Type ChannelType `json:"type"`
	URL  string      `json:"url"`

	// Secret signs webhook requests. It is write-only: never serialized.
	Secret string `json:"-"`

	Enabled   bool      `json:"enabled"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type NotificationChannelRepository interface {
	Create(ctx context.Context, channel *NotificationChannel) error
	List(ctx context.Context) ([]NotificationChannel, error)
	GetByID(ctx context.Context, id string) (*NotificationChannel, error)
	// Update replaces the channel's fields; an empty Secret keeps the
	// current one.
	Update(ctx context.Context, channel *NotificationChannel) error
	Delete(ctx context.Context, id string) error
}
