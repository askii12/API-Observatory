// Package notify delivers incident notifications to channels (ADR-0004).
package notify

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/askii12/api-observatory/internal/domain"
)

// Webhook request headers.
const (
	HeaderEvent     = "X-Observatory-Event"
	HeaderDelivery  = "X-Observatory-Delivery"
	HeaderSignature = "X-Observatory-Signature"
)

// DefaultTimeout bounds one webhook request.
const DefaultTimeout = 10 * time.Second

const maxResponseBodyBytes = 64 * 1024

// ClientFunc returns a client for rawURL. In production it is
// (*probe.SafeHTTP).Client, which only connects to public addresses.
type ClientFunc func(ctx context.Context, rawURL string, timeout time.Duration) (*url.URL, *http.Client, error)

// Payload is the JSON body of a webhook request. It carries the monitor's ID
// and name but never its URL, which may hold credentials.
type Payload struct {
	DeliveryID string           `json:"delivery_id"`
	Event      string           `json:"event"`
	SentAt     time.Time        `json:"sent_at"`
	Monitor    *PayloadMonitor  `json:"monitor"`
	Incident   *PayloadIncident `json:"incident"`
	// ReminderCount is the reminder's number, from 1, on reminder events
	// only (ADR-0023).
	ReminderCount int `json:"reminder_count,omitempty"`
}

type PayloadMonitor struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// PayloadIncident is the incident as webhooks carry it (ADR-0018): its own
// type, so a field added to domain.Incident reaches receivers only when it
// is added here on purpose. AI summaries never do (ADR-0012).
type PayloadIncident struct {
	ID           string              `json:"id"`
	MonitorID    string              `json:"monitor_id"`
	Kind         domain.IncidentKind `json:"kind"`
	OpenedAt     time.Time           `json:"opened_at"`
	ResolvedAt   *time.Time          `json:"resolved_at"`
	FailureCount int                 `json:"failure_count"`
	LastError    *string             `json:"last_error"`
}

func payloadIncident(in domain.Incident) *PayloadIncident {
	return &PayloadIncident{
		ID:           in.ID,
		MonitorID:    in.MonitorID,
		Kind:         in.Kind,
		OpenedAt:     in.OpenedAt,
		ResolvedAt:   in.ResolvedAt,
		FailureCount: in.FailureCount,
		LastError:    in.LastError,
	}
}

// Error is a failed delivery. StatusCode is the HTTP status, 0 when no HTTP
// response arrived (always for email).
type Error struct {
	StatusCode int
	msg        string
	// permanent marks a failure retrying cannot fix whatever its status
	// code, such as an SMTP 5xx reply or missing configuration.
	permanent bool
}

func (e *Error) Error() string { return e.msg }

// Permanent reports whether retrying cannot help (ADR-0004).
func (e *Error) Permanent() bool {
	return e.permanent || domain.PermanentDeliveryFailure(e.StatusCode)
}

type WebhookSender struct {
	client  ClientFunc
	timeout time.Duration
	now     func() time.Time
}

func NewWebhookSender(client ClientFunc, timeout time.Duration) *WebhookSender {
	return &WebhookSender{client: client, timeout: timeout, now: time.Now}
}

// Send delivers a notification. It returns nil on a 2xx response and an
// *Error otherwise; error messages never contain the channel URL.
func (s *WebhookSender) Send(ctx context.Context, d domain.NotificationDelivery) error {
	payload := Payload{
		DeliveryID: d.ID,
		Event:      d.Event,
		SentAt:     s.now().UTC(),
	}
	if d.Event != domain.NotificationEventTest {
		payload.Incident = payloadIncident(d.Incident)
		payload.Monitor = &PayloadMonitor{ID: d.Incident.MonitorID, Name: d.MonitorName}
	}
	if d.Event == domain.NotificationEventReminder {
		payload.ReminderCount = d.Sequence
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return &Error{msg: fmt.Sprintf("encode payload: %v", err)}
	}

	return postJSON(ctx, s.client, s.timeout, d.ChannelURL, body, map[string]string{
		HeaderEvent:     d.Event,
		HeaderDelivery:  d.ID,
		HeaderSignature: Sign(d.ChannelSecret, body),
	})
}

// postJSON posts body to rawURL through the SSRF-protected client, within
// timeout, and returns nil on a 2xx response. Errors never contain the URL.
func postJSON(ctx context.Context, clientFor ClientFunc, timeout time.Duration, rawURL string, body []byte, headers map[string]string) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	target, client, err := clientFor(ctx, rawURL, timeout)
	if err != nil {
		return &Error{msg: err.Error()}
	}

	request, err := http.NewRequestWithContext(ctx, http.MethodPost, target.String(), bytes.NewReader(body))
	if err != nil {
		return &Error{msg: fmt.Sprintf("create request: %v", withoutURL(err))}
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("User-Agent", "API-Observatory/1.0")
	for name, value := range headers {
		request.Header.Set(name, value)
	}

	response, err := client.Do(request)
	if err != nil {
		return &Error{msg: fmt.Sprintf("request failed: %v", withoutURL(err))}
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, maxResponseBodyBytes))

	if response.StatusCode < 200 || response.StatusCode > 299 {
		return &Error{
			StatusCode: response.StatusCode,
			msg:        fmt.Sprintf("unexpected HTTP status code: %d", response.StatusCode),
		}
	}
	return nil
}

// Sign returns the X-Observatory-Signature value for body: "sha256=" and the
// hex HMAC-SHA256 of the body keyed with the channel secret. Receivers
// recompute it over the raw body and compare in constant time; the body's
// sent_at lets them reject replays.
func Sign(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

// withoutURL drops the URL that net/http quotes in its errors: a webhook URL
// often embeds a token, and errors are stored and logged.
func withoutURL(err error) error {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		return urlErr.Err
	}
	return err
}
