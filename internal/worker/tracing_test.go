package worker

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"github.com/askii12/api-observatory/internal/domain"
)

func newSpanRecorder(t *testing.T) (*tracetest.SpanRecorder, trace.Tracer) {
	t.Helper()

	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })

	return recorder, provider.Tracer("test")
}

func spanAttribute(span sdktrace.ReadOnlySpan, key attribute.Key) (attribute.Value, bool) {
	for _, kv := range span.Attributes() {
		if kv.Key == key {
			return kv.Value, true
		}
	}
	return attribute.Value{}, false
}

func claimerReturning(monitors ...domain.Monitor) *fakeClaimer {
	return &fakeClaimer{
		claimFn: func(context.Context, string, int, time.Duration) ([]domain.Monitor, error) {
			return monitors, nil
		},
	}
}

func TestPollTracesEachMonitorSeparately(t *testing.T) {
	recorder, tracer := newSpanRecorder(t)

	claimer := claimerReturning(domain.Monitor{ID: "monitor-1"}, domain.Monitor{ID: "monitor-2"})

	// Lease cleanup must run inside the monitor's trace, so its queries
	// become child spans.
	var mu sync.Mutex
	completeTraces := map[string]trace.TraceID{}
	claimer.completeFn = func(ctx context.Context, monitorID, _ string) error {
		mu.Lock()
		defer mu.Unlock()
		completeTraces[monitorID] = trace.SpanContextFromContext(ctx).TraceID()
		return nil
	}

	handler := &fakeHandler{handleFn: func(context.Context, domain.Monitor) error { return nil }}

	worker, err := New(testConfig(), claimer, handler, nil, nil)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	worker.tracer = tracer

	// A span already in the poll context must not become the parent.
	pollCtx, pollSpan := tracer.Start(context.Background(), "outer")
	if err := worker.poll(pollCtx, pollCtx); err != nil {
		t.Fatalf("poll() error = %v", err)
	}
	pollSpan.End()

	spans := map[string]sdktrace.ReadOnlySpan{}
	for _, span := range recorder.Ended() {
		if span.Name() != "process monitor" {
			continue
		}
		id, _ := spanAttribute(span, "monitor.id")
		spans[id.AsString()] = span
	}

	if len(spans) != 2 {
		t.Fatalf("process monitor spans = %d, want one per monitor", len(spans))
	}

	for monitorID, span := range spans {
		if span.Parent().IsValid() {
			t.Errorf("%s: span has a parent, want a new root", monitorID)
		}
		if workerID, _ := spanAttribute(span, "worker.id"); workerID.AsString() != "test-worker" {
			t.Errorf("%s: worker.id = %q, want test-worker", monitorID, workerID.AsString())
		}
		if span.Status().Code != codes.Unset {
			t.Errorf("%s: status = %v, want unset", monitorID, span.Status().Code)
		}
		if completeTraces[monitorID] != span.SpanContext().TraceID() {
			t.Errorf("%s: Complete ran outside the monitor's trace", monitorID)
		}
	}

	if spans["monitor-1"].SpanContext().TraceID() == spans["monitor-2"].SpanContext().TraceID() {
		t.Error("monitors share a trace, want one trace per monitor")
	}
}

func TestTraceMonitorMarksFailures(t *testing.T) {
	tests := []struct {
		name       string
		handlerErr error
		wantStatus codes.Code
	}{
		{name: "handler error", handlerErr: errors.New("database unavailable"), wantStatus: codes.Error},
		{name: "lost lease", handlerErr: domain.ErrLeaseLost, wantStatus: codes.Unset},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			recorder, tracer := newSpanRecorder(t)
			logger, logs := newTestLogger()

			handler := &fakeHandler{handleFn: func(context.Context, domain.Monitor) error { return tt.handlerErr }}

			worker, err := New(testConfig(), claimerReturning(domain.Monitor{ID: "monitor-1"}), handler, logger, nil)
			if err != nil {
				t.Fatalf("New() error = %v", err)
			}
			worker.tracer = tracer

			if err := worker.poll(context.Background(), context.Background()); err != nil {
				t.Fatalf("poll() error = %v", err)
			}

			spans := recorder.Ended()
			if len(spans) != 1 {
				t.Fatalf("spans = %d, want 1", len(spans))
			}
			span := spans[0]

			if span.Status().Code != tt.wantStatus {
				t.Errorf("status = %v, want %v", span.Status().Code, tt.wantStatus)
			}
			if len(span.Events()) == 0 || span.Events()[0].Name != "exception" {
				t.Error("error was not recorded on the span")
			}

			records := logs()
			if len(records) != 1 {
				t.Fatalf("log records = %d, want 1", len(records))
			}
			if records[0]["trace_id"] != span.SpanContext().TraceID().String() {
				t.Errorf("log trace_id = %v, want the span's trace ID", records[0]["trace_id"])
			}
		})
	}
}

func TestLogMonitorErrorOmitsTraceIDWithoutTrace(t *testing.T) {
	logger, logs := newTestLogger()

	worker, err := New(testConfig(), claimerReturning(), &fakeHandler{}, logger, nil)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	worker.logMonitorError(context.Background(), domain.Monitor{ID: "monitor-1"}, errors.New("boom"))

	if records := logs(); len(records) != 1 || records[0]["trace_id"] != nil {
		t.Errorf("records = %v, want one record without trace_id", records)
	}
}

func TestProbeHandlerTracesProbe(t *testing.T) {
	recorder, tracer := newSpanRecorder(t)

	statusCode := 503
	engine := &fakeProbeEngine{
		checkFn: func(context.Context, domain.Monitor) domain.ProbeResult {
			return domain.ProbeResult{Status: domain.ProbeStatusFailure, StatusCode: &statusCode, LatencyMs: 42}
		},
	}

	var saveSpan trace.SpanContext
	results := &fakeProbeResultRepository{
		createFn: func(ctx context.Context, _ domain.ProbeResult) error {
			saveSpan = trace.SpanContextFromContext(ctx)
			return nil
		},
	}

	handler, err := NewProbeHandler(engine, results, domain.DefaultLocation, nil)
	if err != nil {
		t.Fatalf("NewProbeHandler() error = %v", err)
	}
	handler.tracer = tracer

	ctx, parent := tracer.Start(context.Background(), "process monitor")
	monitor := domain.Monitor{ID: "monitor-1", URL: "https://example.com/?token=secret", TimeoutMs: 5000}
	if err := handler.Handle(ctx, monitor); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	parent.End()

	var probe sdktrace.ReadOnlySpan
	for _, span := range recorder.Ended() {
		if span.Name() == "probe" {
			probe = span
		}
	}
	if probe == nil {
		t.Fatal("no probe span")
	}

	if probe.Parent().SpanID() != parent.SpanContext().SpanID() {
		t.Error("probe span is not a child of the monitor span")
	}
	if got, _ := spanAttribute(probe, "probe.status"); got.AsString() != string(domain.ProbeStatusFailure) {
		t.Errorf("probe.status = %q, want failure", got.AsString())
	}
	if got, _ := spanAttribute(probe, "http.response.status_code"); got.AsInt64() != 503 {
		t.Errorf("http.response.status_code = %d, want 503", got.AsInt64())
	}
	// A failed probe is a result, not a failure of the worker.
	if probe.Status().Code != codes.Unset {
		t.Errorf("status = %v, want unset for a failed probe", probe.Status().Code)
	}
	for _, kv := range probe.Attributes() {
		if kv.Value.Emit() == monitor.URL {
			t.Errorf("attribute %s holds the monitor URL", kv.Key)
		}
	}

	// The result is saved in the monitor's span, not inside the probe span.
	if saveSpan.SpanID() != parent.SpanContext().SpanID() {
		t.Error("result was not saved in the monitor's span")
	}
}
