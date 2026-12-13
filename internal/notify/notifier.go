package notify

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"go.opentelemetry.io/otel/trace"

	"github.com/askii12/api-observatory/internal/domain"
)

const (
	// BatchSize is how many notifications one poll claims; they are sent
	// concurrently.
	BatchSize = 20

	// LeaseDuration covers one batch: every request is bounded by the
	// sender's timeout (DefaultTimeout), plus time to record the outcome.
	LeaseDuration = time.Minute

	// maxErrorLength bounds the last_error stored with a notification.
	maxErrorLength = 500
)

type Sender interface {
	Send(ctx context.Context, d domain.NotificationDelivery) error
}

// Notifier delivers the outbox: it claims due notifications, sends them and
// records each outcome (sent, retry later, or failed). It runs in the worker
// process next to the monitor loop; several workers share the outbox through
// leases.
type Notifier struct {
	outbox       domain.NotificationOutbox
	sender       Sender
	workerID     string
	pollInterval time.Duration
	logger       *slog.Logger
	metrics      *Metrics
	tracer       trace.Tracer
}

func NewNotifier(
	outbox domain.NotificationOutbox,
	sender Sender,
	workerID string,
	pollInterval time.Duration,
	logger *slog.Logger,
	metrics *Metrics,
) (*Notifier, error) {
	switch {
	case outbox == nil:
		return nil, errors.New("notification outbox must not be nil")
	case sender == nil:
		return nil, errors.New("sender must not be nil")
	case workerID == "":
		return nil, errors.New("worker ID must not be empty")
	case pollInterval <= 0:
		return nil, errors.New("poll interval must be positive")
	case logger == nil:
		return nil, errors.New("logger must not be nil")
	}

	// Nil metrics fall back to collectors that are not exported.
	if metrics == nil {
		metrics = NewMetrics(nil)
	}

	return &Notifier{
		outbox:       outbox,
		sender:       sender,
		workerID:     workerID,
		pollInterval: pollInterval,
		logger:       logger,
		metrics:      metrics,
		tracer:       defaultTracer(),
	}, nil
}

// Run delivers until ctx is cancelled. A full batch is followed by the next
// one at once, so a backlog drains without waiting for the poll interval.
// Deliveries in flight at shutdown finish (bounded by the sender's timeout)
// and record their outcome, so they are not counted as failed attempts.
func (n *Notifier) Run(ctx context.Context) {
	ticker := time.NewTicker(n.pollInterval)
	defer ticker.Stop()

	for {
		claimed, err := n.processBatch(ctx)
		if err != nil && ctx.Err() == nil {
			n.metrics.claimErrors.Inc()
			n.logger.ErrorContext(ctx, "claim due notifications failed", "error", err)
		}

		if claimed < BatchSize || err != nil {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		} else if ctx.Err() != nil {
			return
		}
	}
}

// processBatch claims one batch, delivers it and returns its size.
func (n *Notifier) processBatch(ctx context.Context) (int, error) {
	deliveries, err := n.outbox.ClaimDue(ctx, n.workerID, BatchSize, LeaseDuration)
	if err != nil {
		return 0, err
	}

	deliverCtx := context.WithoutCancel(ctx)
	var wg sync.WaitGroup
	for _, d := range deliveries {
		wg.Go(func() { n.traceDelivery(deliverCtx, d) })
	}
	wg.Wait()

	return len(deliveries), nil
}

// deliver sends d, records the outcome and returns it with the error that
// kept it from being recorded, if any.
func (n *Notifier) deliver(ctx context.Context, d domain.NotificationDelivery) (string, error) {
	attempt := d.Attempts + 1
	logger := n.logger.With(
		"notification_id", d.ID,
		"incident_id", d.Incident.ID,
		"channel_id", d.ChannelID,
		"channel_type", d.ChannelType,
		"event", d.Event,
		"attempt", attempt,
	)

	started := time.Now()
	sendErr := n.traceSend(ctx, d)
	n.metrics.duration.Observe(time.Since(started).Seconds())

	var (
		outcome   string
		settleErr error
	)
	switch {
	case sendErr == nil:
		outcome = outcomeSent
		settleErr = n.outbox.MarkSent(ctx, d.ID, n.workerID)
		if settleErr == nil {
			logger.InfoContext(ctx, "notification sent")
		}

	default:
		message := truncate(sendErr.Error(), maxErrorLength)
		statusCode := 0
		permanent := false
		var webhookErr *Error
		if errors.As(sendErr, &webhookErr) {
			statusCode = webhookErr.StatusCode
			permanent = webhookErr.Permanent()
		}
		logger = logger.With("status_code", statusCode, "error", message)

		delay, retry := domain.NotificationRetryDelay(attempt)
		if permanent || !retry {
			outcome = outcomeFailed
			settleErr = n.outbox.MarkFailed(ctx, d.ID, n.workerID, message)
			if settleErr == nil {
				logger.WarnContext(ctx, "notification failed, giving up", "permanent", permanent)
			}
		} else {
			outcome = outcomeRetry
			settleErr = n.outbox.MarkRetry(ctx, d.ID, n.workerID, delay, message)
			if settleErr == nil {
				logger.InfoContext(ctx, "notification delivery failed, will retry", "retry_in", delay)
			}
		}
	}

	// Counted once recorded: with the lease lost, another worker delivers it
	// and counts it there.
	switch {
	case errors.Is(settleErr, domain.ErrLeaseLost):
		n.metrics.recordFailures.WithLabelValues(recordLeaseLost).Inc()
		// Another worker reclaimed it: it will be delivered (again) there.
		logger.WarnContext(ctx, "notification lease lost before recording the outcome", "delivered", sendErr == nil)
	case settleErr != nil:
		n.metrics.recordFailures.WithLabelValues(recordError).Inc()
		logger.ErrorContext(ctx, "record notification outcome failed", "record_error", settleErr, "delivered", sendErr == nil)
	default:
		n.metrics.deliveries.WithLabelValues(outcome).Inc()
	}

	return outcome, settleErr
}

func truncate(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	// Cut at a rune boundary.
	cut := maxBytes
	for cut > 0 && s[cut]&0xC0 == 0x80 {
		cut--
	}
	return fmt.Sprintf("%s…", s[:cut])
}
