package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/askii12/api-observatory/internal/domain"
)

type outcome struct {
	kind      string // sent, retry, failed
	id        string
	workerID  string
	delay     time.Duration
	lastError string
}

type fakeOutbox struct {
	mu       sync.Mutex
	batches  [][]domain.NotificationDelivery // returned by successive claims
	claims   int
	outcomes []outcome
	settle   error
}

func (f *fakeOutbox) ClaimDue(_ context.Context, workerID string, limit int, lease time.Duration) ([]domain.NotificationDelivery, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.claims++
	if limit != BatchSize || lease != LeaseDuration || workerID != "worker-1" {
		return nil, errors.New("unexpected claim arguments")
	}
	if len(f.batches) == 0 {
		return nil, nil
	}
	batch := f.batches[0]
	f.batches = f.batches[1:]
	return batch, nil
}

func (f *fakeOutbox) record(o outcome) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.outcomes = append(f.outcomes, o)
	return f.settle
}

func (f *fakeOutbox) MarkSent(_ context.Context, id, workerID string) error {
	return f.record(outcome{kind: "sent", id: id, workerID: workerID})
}

func (f *fakeOutbox) MarkRetry(_ context.Context, id, workerID string, delay time.Duration, lastError string) error {
	return f.record(outcome{kind: "retry", id: id, workerID: workerID, delay: delay, lastError: lastError})
}

func (f *fakeOutbox) MarkFailed(_ context.Context, id, workerID, lastError string) error {
	return f.record(outcome{kind: "failed", id: id, workerID: workerID, lastError: lastError})
}

type fakeSender struct {
	send func(ctx context.Context, d domain.NotificationDelivery) error
}

func (f fakeSender) Send(ctx context.Context, d domain.NotificationDelivery) error {
	return f.send(ctx, d)
}

func newTestNotifier(t *testing.T, outbox *fakeOutbox, send func(context.Context, domain.NotificationDelivery) error) (*Notifier, *bytes.Buffer) {
	t.Helper()
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	n, err := NewNotifier(outbox, fakeSender{send}, "worker-1", time.Hour, logger)
	if err != nil {
		t.Fatalf("NewNotifier() error = %v", err)
	}
	return n, &logs
}

func TestNotifierOutcomes(t *testing.T) {
	tests := []struct {
		name     string
		attempts int
		sendErr  error
		want     outcome
	}{
		{name: "delivered", sendErr: nil, want: outcome{kind: "sent"}},
		{name: "server error retries", sendErr: &Error{StatusCode: 503, msg: "unexpected HTTP status code: 503"},
			want: outcome{kind: "retry", delay: 30 * time.Second, lastError: "unexpected HTTP status code: 503"}},
		{name: "third failure waits 5m", attempts: 2, sendErr: &Error{msg: "request failed: timeout"},
			want: outcome{kind: "retry", delay: 5 * time.Minute, lastError: "request failed: timeout"}},
		{name: "client error is permanent", sendErr: &Error{StatusCode: 404, msg: "unexpected HTTP status code: 404"},
			want: outcome{kind: "failed", lastError: "unexpected HTTP status code: 404"}},
		{name: "last attempt gives up", attempts: domain.MaxNotificationAttempts - 1, sendErr: &Error{StatusCode: 500, msg: "500"},
			want: outcome{kind: "failed", lastError: "500"}},
		{name: "other error retries", sendErr: errors.New("boom"),
			want: outcome{kind: "retry", delay: 30 * time.Second, lastError: "boom"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			outbox := &fakeOutbox{batches: [][]domain.NotificationDelivery{{{ID: "n-1", Attempts: tt.attempts}}}}
			n, _ := newTestNotifier(t, outbox, func(context.Context, domain.NotificationDelivery) error { return tt.sendErr })

			if claimed, err := n.processBatch(context.Background()); err != nil || claimed != 1 {
				t.Fatalf("processBatch() = %d, %v", claimed, err)
			}

			tt.want.id, tt.want.workerID = "n-1", "worker-1"
			if len(outbox.outcomes) != 1 || outbox.outcomes[0] != tt.want {
				t.Errorf("outcomes = %+v, want %+v", outbox.outcomes, tt.want)
			}
		})
	}
}

func TestNotifierTruncatesStoredError(t *testing.T) {
	outbox := &fakeOutbox{batches: [][]domain.NotificationDelivery{{{ID: "n-1"}}}}
	n, _ := newTestNotifier(t, outbox, func(context.Context, domain.NotificationDelivery) error {
		return errors.New(strings.Repeat("é", 400)) // 800 bytes
	})

	if _, err := n.processBatch(context.Background()); err != nil {
		t.Fatal(err)
	}
	stored := outbox.outcomes[0].lastError
	if len(stored) > maxErrorLength+len("…") || !strings.HasSuffix(stored, "…") || !strings.HasPrefix(stored, "éé") {
		t.Errorf("stored error is %d bytes: %q", len(stored), stored[:20])
	}
	if !json.Valid([]byte(`"` + stored + `"`)) {
		t.Error("truncation split a UTF-8 character")
	}
}

func TestNotifierLogsLostLease(t *testing.T) {
	outbox := &fakeOutbox{
		batches: [][]domain.NotificationDelivery{{{ID: "n-1", ChannelURL: "https://hooks.example.com/?token=secret-token", ChannelSecret: "channel-secret-value"}}},
		settle:  domain.ErrLeaseLost,
	}
	n, logs := newTestNotifier(t, outbox, func(context.Context, domain.NotificationDelivery) error { return nil })

	if _, err := n.processBatch(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(logs.String(), "notification lease lost") {
		t.Errorf("logs = %s", logs)
	}
	if strings.Contains(logs.String(), "secret-token") || strings.Contains(logs.String(), "channel-secret-value") {
		t.Errorf("logs expose the channel URL or secret: %s", logs)
	}
}

// Notifications in a batch are sent concurrently: one slow receiver does not
// hold up the others, and the batch fits in its lease.
func TestNotifierSendsBatchConcurrently(t *testing.T) {
	batch := make([]domain.NotificationDelivery, 5)
	for i := range batch {
		batch[i].ID = string(rune('a' + i))
	}
	outbox := &fakeOutbox{batches: [][]domain.NotificationDelivery{batch}}

	var mu sync.Mutex
	inFlight, peak := 0, 0
	n, _ := newTestNotifier(t, outbox, func(context.Context, domain.NotificationDelivery) error {
		mu.Lock()
		inFlight++
		peak = max(peak, inFlight)
		mu.Unlock()
		time.Sleep(50 * time.Millisecond)
		mu.Lock()
		inFlight--
		mu.Unlock()
		return nil
	})

	if _, err := n.processBatch(context.Background()); err != nil {
		t.Fatal(err)
	}
	if peak != len(batch) || len(outbox.outcomes) != len(batch) {
		t.Errorf("peak concurrency = %d, outcomes = %d; want %d each", peak, len(outbox.outcomes), len(batch))
	}
}

// A delivery in flight when shutdown starts finishes and records its outcome
// instead of being cut off and counted as a failure.
func TestNotifierFinishesInFlightDeliveryOnShutdown(t *testing.T) {
	outbox := &fakeOutbox{batches: [][]domain.NotificationDelivery{{{ID: "n-1"}}}}
	ctx, cancel := context.WithCancel(context.Background())

	n, _ := newTestNotifier(t, outbox, func(sendCtx context.Context, _ domain.NotificationDelivery) error {
		cancel()
		time.Sleep(20 * time.Millisecond)
		return sendCtx.Err()
	})

	done := make(chan struct{})
	go func() { n.Run(ctx); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not return after cancellation")
	}

	if len(outbox.outcomes) != 1 || outbox.outcomes[0].kind != "sent" {
		t.Errorf("outcomes = %+v, want the delivery recorded as sent", outbox.outcomes)
	}
}

// A full batch is followed by another claim at once, without waiting for
// the poll interval (an hour in these tests).
func TestNotifierDrainsBacklog(t *testing.T) {
	full := make([]domain.NotificationDelivery, BatchSize)
	for i := range full {
		full[i].ID = string(rune('A' + i))
	}
	outbox := &fakeOutbox{batches: [][]domain.NotificationDelivery{full, full[:3]}}
	ctx, cancel := context.WithCancel(context.Background())

	n, _ := newTestNotifier(t, outbox, func(context.Context, domain.NotificationDelivery) error { return nil })

	done := make(chan struct{})
	go func() { n.Run(ctx); close(done) }()

	deadline := time.After(2 * time.Second)
	for {
		outbox.mu.Lock()
		got := len(outbox.outcomes)
		outbox.mu.Unlock()
		if got == BatchSize+3 {
			break
		}
		select {
		case <-deadline:
			t.Fatalf("outcomes = %d, want %d without waiting for the poll interval", got, BatchSize+3)
		case <-time.After(5 * time.Millisecond):
		}
	}
	cancel()
	<-done

	if outbox.claims != 2 {
		t.Errorf("claims = %d, want 2 (the partial batch waits for the next poll)", outbox.claims)
	}
}

func TestNewNotifierValidates(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)
	outbox, sender := &fakeOutbox{}, fakeSender{}

	for name, build := range map[string]func() (*Notifier, error){
		"nil outbox":    func() (*Notifier, error) { return NewNotifier(nil, sender, "w", time.Second, logger) },
		"nil sender":    func() (*Notifier, error) { return NewNotifier(outbox, nil, "w", time.Second, logger) },
		"no worker ID":  func() (*Notifier, error) { return NewNotifier(outbox, sender, "", time.Second, logger) },
		"zero interval": func() (*Notifier, error) { return NewNotifier(outbox, sender, "w", 0, logger) },
		"nil logger":    func() (*Notifier, error) { return NewNotifier(outbox, sender, "w", time.Second, nil) },
	} {
		if _, err := build(); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}
