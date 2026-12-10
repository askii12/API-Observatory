package httptransport

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

// tracedServer wires the middleware in production order around a mux.
func tracedServer(t *testing.T) (http.Handler, *tracetest.SpanRecorder, func() []map[string]any) {
	t.Helper()

	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	t.Cleanup(func() { _ = provider.Shutdown(t.Context()) })

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/monitors/{id}", func(w http.ResponseWriter, r *http.Request) {
		LoggerFromContext(r.Context()).InfoContext(r.Context(), "handler log")
		w.WriteHeader(http.StatusNotFound)
	})
	mux.HandleFunc("GET /boom", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	})

	logger, logs := newJSONLogger(t)
	handler := Trace(provider, RequestLogger(logger, Instrument(NewMetrics(nil), mux)))

	return handler, recorder, logs
}

func onlySpan(t *testing.T, recorder *tracetest.SpanRecorder) sdktrace.ReadOnlySpan {
	t.Helper()

	spans := recorder.Ended()
	if len(spans) != 1 {
		t.Fatalf("ended spans = %d, want 1", len(spans))
	}
	return spans[0]
}

func attributeValue(span sdktrace.ReadOnlySpan, key attribute.Key) (attribute.Value, bool) {
	for _, kv := range span.Attributes() {
		if kv.Key == key {
			return kv.Value, true
		}
	}
	return attribute.Value{}, false
}

func TestTraceNamesSpanAfterRoute(t *testing.T) {
	handler, recorder, logs := tracedServer(t)

	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/v1/monitors/abc", nil))

	span := onlySpan(t, recorder)

	if span.Name() != "GET /api/v1/monitors/{id}" {
		t.Errorf("span name = %q, want the route pattern", span.Name())
	}
	if span.SpanKind() != trace.SpanKindServer {
		t.Errorf("span kind = %v, want server", span.SpanKind())
	}
	if route, _ := attributeValue(span, "http.route"); route.AsString() != "/api/v1/monitors/{id}" {
		t.Errorf("http.route = %q, want /api/v1/monitors/{id}", route.AsString())
	}
	if code, _ := attributeValue(span, "http.response.status_code"); code.AsInt64() != http.StatusNotFound {
		t.Errorf("http.response.status_code = %d, want 404", code.AsInt64())
	}
	if span.Status().Code != codes.Unset {
		t.Errorf("span status = %v, want unset for a 4xx", span.Status().Code)
	}

	// Request and handler logs carry the trace ID.
	traceID := span.SpanContext().TraceID().String()
	records := logs() // drains the buffer: read once
	for _, msg := range []string{"http request", "handler log"} {
		record := findRecord(records, msg)
		if record == nil {
			t.Fatalf("no %q record", msg)
		}
		if record["trace_id"] != traceID {
			t.Errorf("%q trace_id = %v, want %s", msg, record["trace_id"], traceID)
		}
	}
}

func TestTraceContinuesCallerTrace(t *testing.T) {
	handler, recorder, _ := tracedServer(t)

	const callerTraceID = "4bf92f3577b34da6a3ce929d0e0e4736"

	req := httptest.NewRequest(http.MethodGet, "/api/v1/monitors/abc", nil)
	req.Header.Set("traceparent", "00-"+callerTraceID+"-00f067aa0ba902b7-01")
	handler.ServeHTTP(httptest.NewRecorder(), req)

	span := onlySpan(t, recorder)

	if got := span.SpanContext().TraceID().String(); got != callerTraceID {
		t.Errorf("trace ID = %s, want the caller's %s", got, callerTraceID)
	}
	if got := span.Parent().SpanID().String(); got != "00f067aa0ba902b7" {
		t.Errorf("parent span ID = %s, want the caller's span", got)
	}
}

func TestTraceMarksServerErrors(t *testing.T) {
	handler, recorder, _ := tracedServer(t)

	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/boom", nil))

	if span := onlySpan(t, recorder); span.Status().Code != codes.Error {
		t.Errorf("span status = %v, want error for a 500", span.Status().Code)
	}
}

func TestTraceUnmatchedRouteUsesMethodName(t *testing.T) {
	handler, recorder, _ := tracedServer(t)

	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/no/such/path", nil))

	span := onlySpan(t, recorder)

	if span.Name() != "GET" {
		t.Errorf("span name = %q, want GET for an unmatched path", span.Name())
	}
	if _, ok := attributeValue(span, "http.route"); ok {
		t.Error("unmatched request has an http.route attribute")
	}
}

// Without tracing, nothing is added to the logs.
func TestRequestLoggerOmitsTraceIDWithoutTracing(t *testing.T) {
	logger, logs := newJSONLogger(t)

	RequestLogger(logger, http.NotFoundHandler()).ServeHTTP(
		httptest.NewRecorder(),
		httptest.NewRequest(http.MethodGet, "/", nil),
	)

	if record := findRecord(logs(), "http request"); record == nil || record["trace_id"] != nil {
		t.Errorf("record = %v, want no trace_id", record)
	}
}
