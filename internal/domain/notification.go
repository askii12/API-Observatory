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

// NotificationChannel is where incident notifications are delivered. An
// enabled channel receives every incident (ADR-0004), or with Tags only those
// of monitors with any of them (ADR-0024). Which fields it has
// depends on its type (ADR-0014): webhooks a URL and a secret, Slack a URL,
// email recipients.
type NotificationChannel struct {
	ID   string      `json:"id"`
	Name string      `json:"name"`
	Type ChannelType `json:"type"`
	// URL is nil for email channels.
	URL *string `json:"url"`
	// Recipients are the addresses of an email channel; nil otherwise.
	Recipients []string `json:"recipients"`
	// Tags route incidents to the channel (ADR-0024): empty receives every
	// incident, otherwise those of monitors with any of these tags. Sorted,
	// never nil.
	Tags []string `json:"tags"`

	// Secret signs webhook requests; empty for other types. It is
	// write-only: never serialized.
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

// Notification events. opened and resolved match IncidentTransition; test is
// sent on request and never stored.
const (
	NotificationEventOpened   = string(IncidentOpened)
	NotificationEventResolved = string(IncidentResolved)
	// NotificationEventReminder repeats opened for an open, unacknowledged
	// down incident (ADR-0023).
	NotificationEventReminder = "reminder"
	NotificationEventTest     = "test"
)

// MaxNotificationAttempts is how many times a notification is tried before
// it is marked failed (ADR-0004).
const MaxNotificationAttempts = 10

// notificationBackoff is the wait after the 1st, 2nd, ... failed attempt; the
// last value repeats. With MaxNotificationAttempts the retries span about
// 5 h 20 min (ADR-0004 rounds it to 6 hours).
var notificationBackoff = []time.Duration{
	30 * time.Second,
	time.Minute,
	5 * time.Minute,
	15 * time.Minute,
	time.Hour,
}

// NotificationRetryDelay returns how long to wait before the next attempt
// after attempts failed ones, and false when no attempt is left.
func NotificationRetryDelay(attempts int) (time.Duration, bool) {
	if attempts < 1 || attempts >= MaxNotificationAttempts {
		return 0, false
	}
	return notificationBackoff[min(attempts, len(notificationBackoff))-1], true
}

// PermanentDeliveryFailure reports whether an HTTP status means retrying is
// pointless: a 4xx other than 408 Request Timeout and 429 Too Many Requests.
func PermanentDeliveryFailure(statusCode int) bool {
	return statusCode >= 400 && statusCode < 500 &&
		statusCode != 408 && statusCode != 429
}

// NotificationDelivery is a claimed notification with everything needed to
// deliver it.
type NotificationDelivery struct {
	ID       string
	Event    string
	Attempts int // made before this one

	ChannelID     string
	ChannelType   ChannelType
	ChannelURL    string // empty for email
	ChannelSecret string // webhooks only
	Recipients    []string

	Incident    Incident
	MonitorName string
	// Sequence is the reminder's number, from 1; 0 for other events.
	Sequence int
	// QueuedAt is when the notification was queued: a reminder says how
	// long the incident had been open then.
	QueuedAt time.Time
}

// NotificationOutbox is the delivery side of the outbox. Every method but
// ClaimDue returns ErrLeaseLost if workerID no longer holds the lease.
type NotificationOutbox interface {
	ClaimDue(ctx context.Context, workerID string, limit int, leaseDuration time.Duration) ([]NotificationDelivery, error)
	MarkSent(ctx context.Context, id, workerID string) error
	// MarkRetry counts a failed attempt and schedules the next one.
	MarkRetry(ctx context.Context, id, workerID string, retryAfter time.Duration, lastError string) error
	// MarkFailed counts a failed attempt and gives up.
	MarkFailed(ctx context.Context, id, workerID string, lastError string) error
}

// ChannelTestResult is the outcome of sending a test event to a channel.
type ChannelTestResult struct {
	Delivered bool `json:"delivered"`
	// StatusCode is the receiver's response status; omitted when no
	// response arrived.
	StatusCode int    `json:"status_code,omitempty"`
	Error      string `json:"error,omitempty"`
}

// AlertingState is a snapshot of incidents and the outbox, exported as
// gauges.
type AlertingState struct {
	OpenIncidents        int
	PendingNotifications int
	// OverdueAge is how long the most overdue pending notification has been
	// due without being delivered; 0 when none is overdue. It grows when
	// delivery stalls, unlike the pending count, which also holds
	// notifications waiting for a scheduled retry.
	OverdueAge time.Duration
}
