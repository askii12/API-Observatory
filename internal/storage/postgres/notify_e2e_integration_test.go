package postgres

import (
	"context"
	"crypto/hmac"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"github.com/askii12/api-observatory/internal/domain"
	"github.com/askii12/api-observatory/internal/notify"
)

// localClient reaches the test receiver on 127.0.0.1, which the production
// client (probe.SafeHTTP) refuses by design.
func localClient(_ context.Context, rawURL string, _ time.Duration) (*url.URL, *http.Client, error) {
	target, err := url.Parse(rawURL)
	return target, http.DefaultClient, err
}

// From a failed probe to a verified webhook request: Record queues the
// notification, the notifier claims and sends it, and the outbox marks it
// sent. The receiver fails once first, to exercise the retry.
func TestNotificationDeliveredEndToEnd(t *testing.T) {
	db, monitorRepo := setupIntegrationDB(t)
	channels := NewNotificationChannelRepository(db)

	type received struct {
		event, delivery string
		payload         notify.Payload
	}
	requests := make(chan received, 4)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if !hmac.Equal([]byte(r.Header.Get(notify.HeaderSignature)), []byte(notify.Sign(testChannelSecret, body))) {
			t.Error("signature does not verify")
		}
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		var payload notify.Payload
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Errorf("decode payload: %v", err)
		}
		requests <- received{r.Header.Get(notify.HeaderEvent), r.Header.Get(notify.HeaderDelivery), payload}
	}))
	t.Cleanup(server.Close)

	channel := &domain.NotificationChannel{
		Name: "receiver", Type: domain.ChannelTypeWebhook, URL: &server.URL, Secret: testChannelSecret, Enabled: true,
	}
	if err := channels.Create(context.Background(), channel); err != nil {
		t.Fatal(err)
	}
	change := openIncidentWithNotifications(t, db, monitorRepo)

	notifier, err := notify.NewNotifier(
		NewNotificationOutbox(db),
		notify.NewWebhookSender(localClient, time.Second),
		"worker-e2e",
		20*time.Millisecond,
		slog.New(slog.DiscardHandler),
		nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { notifier.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })

	// The 503 scheduled a retry in 30 s; bring it forward once it is recorded.
	deadline := time.After(5 * time.Second)
	for {
		var attempts int
		if err := db.QueryRow(`SELECT attempts FROM notifications WHERE incident_id = $1`, change.IncidentID).Scan(&attempts); err != nil {
			t.Fatal(err)
		}
		if attempts == 1 {
			break
		}
		select {
		case <-deadline:
			t.Fatal("the first, failed attempt was not recorded")
		case <-time.After(10 * time.Millisecond):
		}
	}
	if _, err := db.Exec(`UPDATE notifications SET next_attempt_at = NOW() WHERE incident_id = $1`, change.IncidentID); err != nil {
		t.Fatal(err)
	}

	var got received
	select {
	case got = <-requests:
	case <-time.After(5 * time.Second):
		t.Fatal("the retry was not delivered")
	}
	if got.event != "opened" || got.payload.Incident == nil || got.payload.Incident.ID != change.IncidentID ||
		got.payload.Monitor == nil || got.payload.Monitor.Name != "Alerting test" || got.payload.DeliveryID != got.delivery {
		t.Errorf("received = %+v", got)
	}

	var status string
	var attempts int
	for range 100 {
		if err := db.QueryRow(`SELECT status, attempts FROM notifications WHERE incident_id = $1`, change.IncidentID).Scan(&status, &attempts); err != nil {
			t.Fatal(err)
		}
		if status == "sent" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if status != "sent" || attempts != 2 {
		t.Errorf("notification = %s after %d attempts, want sent after 2", status, attempts)
	}
}
