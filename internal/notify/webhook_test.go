package notify

import (
	"context"
	"crypto/hmac"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/askii12/api-observatory/internal/domain"
	"github.com/askii12/api-observatory/internal/probe"
)

const testSecret = "0123456789abcdef-test"

// plainClient reaches the local test server, which SafeHTTP would refuse.
func plainClient(_ context.Context, rawURL string, _ time.Duration) (*url.URL, *http.Client, error) {
	target, err := url.Parse(rawURL)
	if err != nil {
		return nil, nil, err
	}
	return target, &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, nil
}

func testDelivery(serverURL string) domain.NotificationDelivery {
	lastError := "status 503"
	return domain.NotificationDelivery{
		ID:            "notification-1",
		Event:         domain.NotificationEventOpened,
		ChannelURL:    serverURL + "/hook?token=hook-token",
		ChannelSecret: testSecret,
		Incident: domain.Incident{
			ID: "incident-1", MonitorID: "monitor-1", FailureCount: 3, LastError: &lastError,
			OpenedAt: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC),
		},
		MonitorName: "API",
	}
}

type captured struct {
	header http.Header
	body   []byte
}

func newReceiver(t *testing.T, status int) (*httptest.Server, chan captured) {
	t.Helper()
	requests := make(chan captured, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.Method != http.MethodPost {
			t.Errorf("method = %s, want POST", r.Method)
		}
		requests <- captured{header: r.Header.Clone(), body: body}
		w.WriteHeader(status)
	}))
	t.Cleanup(server.Close)
	return server, requests
}

func TestSendDeliversSignedPayload(t *testing.T) {
	server, requests := newReceiver(t, http.StatusNoContent)
	sender := NewWebhookSender(plainClient, time.Second)
	sender.now = func() time.Time { return time.Date(2026, 12, 1, 10, 0, 5, 0, time.UTC) }

	if err := sender.Send(context.Background(), testDelivery(server.URL)); err != nil {
		t.Fatalf("Send() error = %v", err)
	}

	got := <-requests
	if got.header.Get(HeaderEvent) != "opened" || got.header.Get(HeaderDelivery) != "notification-1" ||
		got.header.Get("Content-Type") != "application/json" {
		t.Errorf("headers = %v", got.header)
	}

	// The receiver's check: recompute over the raw body, compare in constant time.
	if !hmac.Equal([]byte(got.header.Get(HeaderSignature)), []byte(Sign(testSecret, got.body))) {
		t.Error("signature does not verify with the channel secret")
	}
	if hmac.Equal([]byte(got.header.Get(HeaderSignature)), []byte(Sign("another-secret-value", got.body))) {
		t.Error("signature verifies with a different secret")
	}

	var payload Payload
	if err := json.Unmarshal(got.body, &payload); err != nil {
		t.Fatalf("decode payload: %v", err)
	}
	if payload.DeliveryID != "notification-1" || payload.Event != "opened" ||
		!payload.SentAt.Equal(time.Date(2026, 12, 1, 10, 0, 5, 0, time.UTC)) ||
		payload.Monitor == nil || *payload.Monitor != (PayloadMonitor{ID: "monitor-1", Name: "API"}) ||
		payload.Incident == nil || payload.Incident.ID != "incident-1" || payload.Incident.FailureCount != 3 {
		t.Errorf("payload = %s", got.body)
	}
	if strings.Contains(string(got.body), testSecret) {
		t.Error("payload contains the secret")
	}
}

func TestSendTestEventHasNoIncident(t *testing.T) {
	server, requests := newReceiver(t, http.StatusOK)
	d := testDelivery(server.URL)
	d.Event = domain.NotificationEventTest

	if err := NewWebhookSender(plainClient, time.Second).Send(context.Background(), d); err != nil {
		t.Fatalf("Send() error = %v", err)
	}
	got := <-requests
	var payload map[string]any
	if err := json.Unmarshal(got.body, &payload); err != nil {
		t.Fatal(err)
	}
	if payload["event"] != "test" || payload["incident"] != nil || payload["monitor"] != nil {
		t.Errorf("payload = %s, want a test event with null incident and monitor", got.body)
	}
}

func TestSendClassifiesFailures(t *testing.T) {
	for status, permanent := range map[int]bool{
		http.StatusBadRequest: true, http.StatusNotFound: true, http.StatusGone: true,
		http.StatusRequestTimeout: false, http.StatusTooManyRequests: false,
		http.StatusInternalServerError: false, http.StatusServiceUnavailable: false,
		http.StatusFound: false,
	} {
		server, _ := newReceiver(t, status)
		err := NewWebhookSender(plainClient, time.Second).Send(context.Background(), testDelivery(server.URL))

		var sendErr *Error
		if !errors.As(err, &sendErr) {
			t.Fatalf("status %d: error = %v, want *Error", status, err)
		}
		if sendErr.StatusCode != status || sendErr.Permanent() != permanent {
			t.Errorf("status %d: StatusCode %d, Permanent %v; want permanent %v", status, sendErr.StatusCode, sendErr.Permanent(), permanent)
		}
	}
}

func TestSendErrorsHideTheURL(t *testing.T) {
	// Nothing listens: a transport error, which net/http quotes with the URL.
	server := httptest.NewServer(http.NotFoundHandler())
	deadURL := server.URL
	server.Close()

	err := NewWebhookSender(plainClient, time.Second).Send(context.Background(), testDelivery(deadURL))
	var sendErr *Error
	if !errors.As(err, &sendErr) || sendErr.StatusCode != 0 || sendErr.Permanent() {
		t.Fatalf("error = %v, want a retryable *Error without status", err)
	}
	if strings.Contains(err.Error(), "hook-token") || strings.Contains(err.Error(), deadURL) {
		t.Errorf("error %q contains the URL", err)
	}
}

func TestSendTimesOut(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	t.Cleanup(func() { close(release); server.Close() })

	started := time.Now()
	err := NewWebhookSender(plainClient, 100*time.Millisecond).Send(context.Background(), testDelivery(server.URL))
	if err == nil || time.Since(started) > 2*time.Second {
		t.Fatalf("Send() = %v after %v, want a timeout error within the timeout", err, time.Since(started))
	}
}

// With the production client, a channel pointing at the internal network is
// refused before any connection (the receiver is on 127.0.0.1).
func TestSendRefusesPrivateAddresses(t *testing.T) {
	server, requests := newReceiver(t, http.StatusOK)

	err := NewWebhookSender(probe.NewSafeHTTP(nil).Client, time.Second).Send(context.Background(), testDelivery(server.URL))
	if err == nil {
		t.Fatal("Send() to 127.0.0.1 succeeded, want it refused")
	}
	select {
	case <-requests:
		t.Error("the private receiver got a request")
	default:
	}
}

// The payload carries exactly these keys (ADR-0018): a field added to
// domain.Incident, like the AI summary (ADR-0012), must not reach webhooks
// unless it is added to PayloadIncident on purpose.
func TestSendPayloadKeys(t *testing.T) {
	server, requests := newReceiver(t, http.StatusOK)
	d := testDelivery(server.URL)
	summary, model, at := "Checks failed from eu for 5 minutes.", "claude-opus-5-5", time.Date(2026, 12, 1, 11, 0, 0, 0, time.UTC)
	d.Incident.Kind = domain.IncidentKindDown
	d.Incident.Summary, d.Incident.SummaryModel, d.Incident.SummaryCreatedAt = &summary, &model, &at

	if err := NewWebhookSender(plainClient, time.Second).Send(context.Background(), d); err != nil {
		t.Fatalf("Send() error = %v", err)
	}
	got := <-requests

	var top map[string]json.RawMessage
	if err := json.Unmarshal(got.body, &top); err != nil {
		t.Fatal(err)
	}
	payload := map[string]map[string]any{}
	for _, key := range []string{"monitor", "incident"} {
		var fields map[string]any
		if err := json.Unmarshal(top[key], &fields); err != nil {
			t.Fatal(err)
		}
		payload[key] = fields
	}

	keys := func(m map[string]any) []string {
		out := make([]string, 0, len(m))
		for k := range m {
			out = append(out, k)
		}
		slices.Sort(out)
		return out
	}
	topKeys := make([]string, 0, len(top))
	for k := range top {
		topKeys = append(topKeys, k)
	}
	slices.Sort(topKeys)

	for name, c := range map[string]struct{ got, want []string }{
		"payload":  {topKeys, []string{"delivery_id", "event", "incident", "monitor", "sent_at"}},
		"monitor":  {keys(payload["monitor"]), []string{"id", "name"}},
		"incident": {keys(payload["incident"]), []string{"failure_count", "id", "kind", "last_error", "monitor_id", "opened_at", "resolved_at"}},
	} {
		if !slices.Equal(c.got, c.want) {
			t.Errorf("%s keys = %v, want %v", name, c.got, c.want)
		}
	}
	if strings.Contains(string(got.body), summary) {
		t.Error("payload contains the AI summary")
	}
}

func TestSendReminderCarriesItsNumber(t *testing.T) {
	server, requests := newReceiver(t, http.StatusOK)
	d := testDelivery(server.URL)
	if err := NewWebhookSender(plainClient, time.Second).Send(context.Background(), d); err != nil {
		t.Fatal(err)
	}
	if body := (<-requests).body; strings.Contains(string(body), "reminder_count") {
		t.Errorf("opened payload has reminder_count: %s", body)
	}

	d.Event, d.Sequence = domain.NotificationEventReminder, 3
	if err := NewWebhookSender(plainClient, time.Second).Send(context.Background(), d); err != nil {
		t.Fatal(err)
	}
	got := <-requests
	var payload Payload
	if err := json.Unmarshal(got.body, &payload); err != nil {
		t.Fatal(err)
	}
	if got.header.Get(HeaderEvent) != "reminder" || payload.Event != "reminder" || payload.ReminderCount != 3 || payload.Incident == nil {
		t.Errorf("reminder payload = %s", got.body)
	}
}
