package worker

import (
	"context"
	"errors"
	"log/slog"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/askii12/api-observatory/internal/domain"
)

const tracerName = "github.com/askii12/api-observatory/internal/worker"

// defaultTracer uses the global tracer provider, which delegates to the one
// tracing.Setup installs, or does nothing when tracing is off. Tests replace
// the tracer field instead.
func defaultTracer() trace.Tracer {
	return otel.Tracer(tracerName)
}

// traceMonitor processes one monitor in its own trace and logs a failure.
//
// Each monitor is a new root: a poll claims a batch, but the monitors in it
// are unrelated, and one trace per monitor keeps a slow probe easy to find.
// The trace holds the probe and the queries saving the result and settling
// the lease.
func (w *Worker) traceMonitor(ctx context.Context, monitor domain.Monitor) {
	ctx, span := w.tracer.Start(
		ctx,
		"process monitor",
		trace.WithNewRoot(),
		trace.WithAttributes(
			attribute.String("monitor.id", monitor.ID),
			attribute.String("worker.id", w.config.WorkerID),
			attribute.String("worker.location", w.config.Location),
		),
	)
	defer span.End()

	err := w.processMonitor(ctx, monitor)
	if err == nil {
		return
	}

	span.RecordError(err)
	// A lost lease is expected (see logMonitorError), not a failure.
	if !errors.Is(err, domain.ErrLeaseLost) {
		span.SetStatus(codes.Error, "process monitor failed")
	}

	w.logMonitorError(ctx, monitor, err)
}

// traceProbe wraps the probe in a span. The probe request itself carries no
// trace headers: monitored endpoints are third-party, and a probe must send
// exactly the request the monitor describes.
func (h *ProbeHandler) traceProbe(
	ctx context.Context,
	monitor domain.Monitor,
) domain.ProbeResult {
	ctx, span := h.tracer.Start(
		ctx,
		"probe",
		trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(attribute.Int("probe.timeout_ms", monitor.TimeoutMs)),
	)
	defer span.End()

	result := h.engine.Check(ctx, monitor)

	// The monitor URL is left out on purpose: its query string may hold
	// credentials. The monitor ID on the parent span identifies it.
	span.SetAttributes(
		attribute.String("probe.status", string(result.Status)),
		attribute.Int64("probe.latency_ms", result.LatencyMs),
	)
	if result.StatusCode != nil {
		span.SetAttributes(attribute.Int("http.response.status_code", *result.StatusCode))
	}
	// A failed probe (endpoint down) is a result, not a worker failure: the span
	// status stays unset, and probe.status says what happened.

	return result
}

// traceIDAttr returns the trace ID as a log attribute, or an empty attribute
// (dropped by slog) when the context holds no trace.
func traceIDAttr(ctx context.Context) any {
	spanContext := trace.SpanContextFromContext(ctx)
	if !spanContext.IsValid() {
		return slog.Attr{}
	}
	return slog.String("trace_id", spanContext.TraceID().String())
}
