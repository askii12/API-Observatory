package notify

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/askii12/api-observatory/internal/domain"
)

func TestSlackSender(t *testing.T) {
	bodies := make(chan []byte, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		bodies <- body
		_, _ = io.WriteString(w, "ok")
	}))
	t.Cleanup(server.Close)

	d := testDelivery(server.URL)
	d.ChannelType = domain.ChannelTypeSlack
	d.Incident.Kind = domain.IncidentKindDown
	d.ChannelSecret = ""
	d.MonitorName = "API <!channel> & co"
	hostile := "boom <https://evil.example|click> `code`\n<@U123>"
	d.Incident.LastError = &hostile

	if err := NewSlackSender(plainClient, time.Second, "https://observatory.example.com/").Send(context.Background(), d); err != nil {
		t.Fatal(err)
	}
	var payload slackPayload
	if err := json.Unmarshal(<-bodies, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Text != "Down: API &lt;!channel&gt; &amp; co" {
		t.Errorf("text = %q", payload.Text)
	}
	block := payload.Blocks[0].Text.Text
	for _, want := range []string{
		":red_circle: *Down*: API &lt;!channel&gt; &amp; co",
		"Opened: 2026-12-01 10:00:00 UTC.",
		"Failed checks in a row: 3.",
		"`boom &lt;https://evil.example|click&gt; 'code' &lt;@U123&gt;`",
		"<https://observatory.example.com/monitors/monitor-1|Open in API Observatory>",
	} {
		if !strings.Contains(block, want) {
			t.Errorf("block lacks %q:\n%s", want, block)
		}
	}
	// Only the dashboard link may open with an unescaped "<".
	if strings.Count(block, "<") != 1 {
		t.Errorf("block has unescaped markup:\n%s", block)
	}
}

func TestSlackSenderFailures(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "invalid_token", http.StatusForbidden)
	}))
	t.Cleanup(server.Close)

	d := testDelivery(server.URL)
	err := NewSlackSender(plainClient, time.Second, "").Send(context.Background(), d)
	var sendErr *Error
	if !errors.As(err, &sendErr) || sendErr.StatusCode != http.StatusForbidden || !sendErr.Permanent() {
		t.Errorf("err = %v, want a permanent 403", err)
	}
	if strings.Contains(err.Error(), "hook-token") {
		t.Errorf("error leaks the URL: %v", err)
	}
}

func TestNewMessage(t *testing.T) {
	d := testDelivery("https://x")
	d.Incident.Kind = domain.IncidentKindDown
	resolved := d.Incident.OpenedAt.Add(12 * time.Minute)
	d.Event, d.Incident.ResolvedAt = domain.NotificationEventResolved, &resolved
	m := newMessage(d, "")
	if m.Summary() != "Resolved: API" || m.Link != "" || !strings.Contains(strings.Join(m.Lines, " "), "Incident: Down. Opened: 2026-12-01 10:00:00 UTC. Resolved: 2026-12-01 10:12:00 UTC, after 12m0s.") {
		t.Errorf("resolved = %+v", m)
	}

	d.Event, d.Incident.Kind = domain.NotificationEventOpened, domain.IncidentKindLatencyAnomaly
	if m := newMessage(d, ""); m.Summary() != "Latency anomaly: API" || strings.Contains(strings.Join(m.Lines, " "), "Failed checks") {
		t.Errorf("anomaly = %+v", m)
	}

	long := strings.Repeat("x", 600) + "\r\nBcc: someone"
	d.Incident.LastError = &long
	if m := newMessage(d, ""); len(m.Error) > maxMessageErrorLength+len("…") || strings.ContainsAny(m.Error, "\r\n") {
		t.Errorf("error not bounded to one line: %d bytes", len(m.Error))
	}

	reminder := testDelivery("https://x")
	reminder.Event, reminder.Incident.Kind, reminder.Sequence = domain.NotificationEventReminder, domain.IncidentKindDown, 2
	reminder.QueuedAt = reminder.Incident.OpenedAt.Add(75 * time.Minute)
	if m := newMessage(reminder, ""); m.Summary() != "Still down: API" || !strings.Contains(strings.Join(m.Lines, " "), "Open for 1 h 15 min, not acknowledged (reminder 2).") {
		t.Errorf("reminder = %+v", m)
	}

	if m := newMessage(domain.NotificationDelivery{Event: domain.NotificationEventTest}, "https://o.example/"); m.Summary() != "Test notification" || m.Link != "https://o.example" {
		t.Errorf("test = %+v", m)
	}
}

func TestChannelSenderRoutesByType(t *testing.T) {
	var got []string
	fake := func(name string) Sender {
		return senderFunc(func(context.Context, domain.NotificationDelivery) error { got = append(got, name); return nil })
	}
	c := NewChannelSender(fake("webhook"), fake("slack"), fake("email"))
	for _, typ := range []domain.ChannelType{domain.ChannelTypeEmail, domain.ChannelTypeSlack, domain.ChannelTypeWebhook} {
		if err := c.Send(context.Background(), domain.NotificationDelivery{ChannelType: typ}); err != nil {
			t.Fatal(err)
		}
	}
	if strings.Join(got, ",") != "email,slack,webhook" {
		t.Errorf("routed to %v", got)
	}
	var sendErr *Error
	if err := c.Send(context.Background(), domain.NotificationDelivery{ChannelType: "sms"}); !errors.As(err, &sendErr) || !sendErr.Permanent() {
		t.Errorf("unknown type: %v", err)
	}
}

type senderFunc func(context.Context, domain.NotificationDelivery) error

func (f senderFunc) Send(ctx context.Context, d domain.NotificationDelivery) error { return f(ctx, d) }

func TestFormatDuration(t *testing.T) {
	for d, want := range map[time.Duration]string{
		45 * time.Minute:                "45 min",
		time.Hour:                       "1 h",
		75*time.Minute + 20*time.Second: "1 h 15 min",
		26 * time.Hour:                  "26 h",
		29 * time.Second:                "0 min",
	} {
		if got := formatDuration(d); got != want {
			t.Errorf("formatDuration(%v) = %q, want %q", d, got, want)
		}
	}
}
