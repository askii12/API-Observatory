package notify

import (
	"context"
	"errors"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/askii12/api-observatory/internal/domain"
)

const tracerName = "github.com/askii12/api-observatory/internal/notify"

// defaultTracer uses the global provider, which tracing.Setup configures or
// leaves as a no-op. Tests replace the tracer field.
func defaultTracer() trace.Tracer {
	return otel.Tracer(tracerName)
}

// traceDelivery delivers one notification in its own trace, holding the
// webhook request and the query recording its outcome.
//
// Each notification is a new root, like each monitor: the notifications in
// a batch are unrelated. The channel URL is left out of every span, since
// webhook URLs often embed a token.
func (n *Notifier) traceDelivery(ctx context.Context, d domain.NotificationDelivery) {
	ctx, span := n.tracer.Start(
		ctx,
		"deliver notification",
		trace.WithNewRoot(),
		trace.WithAttributes(
			attribute.String("notification.id", d.ID),
			attribute.String("notification.event", d.Event),
			attribute.Int("notification.attempt", d.Attempts+1),
			attribute.String("incident.id", d.Incident.ID),
			attribute.String("channel.id", d.ChannelID),
			attribute.String("channel.type", string(d.ChannelType)),
			attribute.String("worker.id", n.workerID),
		),
	)
	defer span.End()

	outcome, err := n.deliver(ctx, d)
	if outcome != "" {
		span.SetAttributes(attribute.String("notification.outcome", outcome))
	}
	switch {
	case err == nil && outcome == outcomeFailed:
		span.SetStatus(codes.Error, "notification given up")
	case err != nil:
		span.RecordError(err)
		// A lost lease is expected with several workers, not a failure.
		if !errors.Is(err, domain.ErrLeaseLost) {
			span.SetStatus(codes.Error, "record notification outcome failed")
		}
	}
}

// traceSend wraps the send (webhook, Slack or SMTP) in a client span; the
// name stays "send webhook" so existing trace queries keep working. Requests
// carry no trace headers: receivers are third-party.
func (n *Notifier) traceSend(ctx context.Context, d domain.NotificationDelivery) error {
	ctx, span := n.tracer.Start(ctx, "send webhook", trace.WithSpanKind(trace.SpanKindClient))
	defer span.End()

	err := n.sender.Send(ctx, d)

	var webhookErr *Error
	if errors.As(err, &webhookErr) && webhookErr.StatusCode != 0 {
		span.SetAttributes(attribute.Int("http.response.status_code", webhookErr.StatusCode))
	}
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "delivery failed")
	}
	return err
}
