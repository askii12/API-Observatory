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

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"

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
	n, logs, _ := newMeasuredNotifier(t, outbox, send)
	return n, logs
}

func newMeasuredNotifier(t *testing.T, outbox *fakeOutbox, send func(context.Context, domain.NotificationDelivery) error) (*Notifier, *bytes.Buffer, *Metrics) {
	t.Helper()
	metrics := NewMetrics(nil)
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	n, err := NewNotifier(outbox, fakeSender{send}, "worker-1", time.Hour, logger, metrics)
	if err != nil {
		t.Fatalf("NewNotifier() error = %v", err)
	}
	return n, &logs, metrics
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
		"nil outbox":    func() (*Notifier, error) { return NewNotifier(nil, sender, "w", time.Second, logger, nil) },
		"nil sender":    func() (*Notifier, error) { return NewNotifier(outbox, nil, "w", time.Second, logger, nil) },
		"no worker ID":  func() (*Notifier, error) { return NewNotifier(outbox, sender, "", time.Second, logger, nil) },
		"zero interval": func() (*Notifier, error) { return NewNotifier(outbox, sender, "w", 0, logger, nil) },
		"nil logger":    func() (*Notifier, error) { return NewNotifier(outbox, sender, "w", time.Second, nil, nil) },
	} {
		if _, err := build(); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestNotifierMetrics(t *testing.T) {
	outbox := &fakeOutbox{batches: [][]domain.NotificationDelivery{{
		{ID: "sent"},
		{ID: "retry"},
		{ID: "failed"},
	}}}
	n, _, metrics := newMeasuredNotifier(t, outbox, func(_ context.Context, d domain.NotificationDelivery) error {
		switch d.ID {
		case "retry":
			return &Error{StatusCode: 503, msg: "503"}
		case "failed":
			return &Error{StatusCode: 404, msg: "404"}
		}
		return nil
	})

	if _, err := n.processBatch(context.Background()); err != nil {
		t.Fatal(err)
	}

	for outcome, want := range map[string]float64{outcomeSent: 1, outcomeRetry: 1, outcomeFailed: 1} {
		if got := testutil.ToFloat64(metrics.deliveries.WithLabelValues(outcome)); got != want {
			t.Errorf("deliveries{%s} = %v, want %v", outcome, got, want)
		}
	}
	if got := testutil.CollectAndCount(metrics.duration); got != 1 {
		t.Errorf("duration series = %d", got)
	}
	if count := histogramCount(t, metrics); count != 3 {
		t.Errorf("duration observations = %d, want 3", count)
	}
}

// A lost lease is not counted as an outcome: the worker that reclaimed the
// notification counts it.
func TestNotifierMetricsLeaseLostAndClaimErrors(t *testing.T) {
	outbox := &fakeOutbox{batches: [][]domain.NotificationDelivery{{{ID: "n-1"}}}, settle: domain.ErrLeaseLost}
	n, _, metrics := newMeasuredNotifier(t, outbox, func(context.Context, domain.NotificationDelivery) error { return nil })

	if _, err := n.processBatch(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := testutil.ToFloat64(metrics.deliveries.WithLabelValues(outcomeSent)); got != 0 {
		t.Errorf("deliveries{sent} = %v, want 0", got)
	}
	if got := testutil.ToFloat64(metrics.recordFailures.WithLabelValues(recordLeaseLost)); got != 1 {
		t.Errorf("record_failures{lease_lost} = %v, want 1", got)
	}

	// A claim error is counted, and Run keeps going.
	failing := &failingOutbox{}
	n, _, metrics = newMeasuredNotifier(t, &fakeOutbox{}, nil)
	n.outbox = failing
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { n.Run(ctx); close(done) }()

	deadline := time.Now().Add(2 * time.Second)
	for testutil.ToFloat64(metrics.claimErrors) != 1 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-done
	if got := testutil.ToFloat64(metrics.claimErrors); got != 1 {
		t.Errorf("claim_errors = %v, want 1", got)
	}
}

type failingOutbox struct {
	fakeOutbox
}

func (f *failingOutbox) ClaimDue(context.Context, string, int, time.Duration) ([]domain.NotificationDelivery, error) {
	return nil, errors.New("database unavailable")
}

func histogramCount(t *testing.T, metrics *Metrics) uint64 {
	t.Helper()
	registry := prometheus.NewPedanticRegistry()
	registry.MustRegister(metrics.duration)
	families, err := registry.Gather()
	if err != nil || len(families) != 1 {
		t.Fatalf("gather = %d families, %v", len(families), err)
	}
	return families[0].GetMetric()[0].GetHistogram().GetSampleCount()
}
