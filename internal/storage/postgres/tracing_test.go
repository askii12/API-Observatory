package postgres

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func newTestQueryTracer(t *testing.T) (*queryTracer, *tracetest.SpanRecorder, *sdktrace.TracerProvider) {
	t.Helper()

	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })

	return newQueryTracer(provider), recorder, provider
}

func TestOperationName(t *testing.T) {
	tests := map[string]string{
		"SELECT id FROM monitors":              "SELECT",
		"\n\t\tupdate monitors SET x = 1":      "UPDATE",
		"WITH due AS (SELECT 1)\nSELECT 1":     "WITH",
		"begin isolation level read committed": "BEGIN",
		"COMMIT":                               "COMMIT",
		"SELECT\nid FROM monitors":             "SELECT",
		"   ":                                  "query",
	}

	for sql, want := range tests {
		if got := operationName(sql); got != want {
			t.Errorf("operationName(%q) = %q, want %q", sql, got, want)
		}
	}
}

func TestQueryTracerSkipsQueriesOutsideTrace(t *testing.T) {
	tracer, recorder, _ := newTestQueryTracer(t)

	ctx := tracer.TraceQueryStart(context.Background(), nil, pgx.TraceQueryStartData{SQL: "SELECT 1"})
	tracer.TraceQueryEnd(ctx, nil, pgx.TraceQueryEndData{})

	if spans := recorder.Ended(); len(spans) != 0 {
		t.Errorf("spans = %d, want none for a query outside a trace", len(spans))
	}
}

func TestQueryTracerCreatesChildSpan(t *testing.T) {
	tracer, recorder, provider := newTestQueryTracer(t)

	parentCtx, parent := provider.Tracer("test").Start(context.Background(), "request")

	const sql = "SELECT id FROM monitors WHERE id = $1"
	ctx := tracer.TraceQueryStart(parentCtx, nil, pgx.TraceQueryStartData{
		SQL:  sql,
		Args: []any{"https://user:secret@example.com"},
	})
	tracer.TraceQueryEnd(ctx, nil, pgx.TraceQueryEndData{Err: errors.New("connection reset")})

	spans := recorder.Ended()
	if len(spans) != 1 {
		t.Fatalf("spans = %d, want 1 (the parent must stay open)", len(spans))
	}
	parent.End()
	span := spans[0]

	if span.Name() != "SELECT" {
		t.Errorf("name = %q, want SELECT", span.Name())
	}
	if span.Parent().SpanID() != parent.SpanContext().SpanID() {
		t.Error("query span is not a child of the request span")
	}
	if span.Status().Code != codes.Error {
		t.Errorf("status = %v, want error", span.Status().Code)
	}

	attrs := map[string]string{}
	for _, kv := range span.Attributes() {
		attrs[string(kv.Key)] = kv.Value.Emit()
	}
	if attrs["db.system.name"] != "postgresql" || attrs["db.query.text"] != sql || attrs["db.operation.name"] != "SELECT" {
		t.Errorf("attributes = %v", attrs)
	}
	for key, value := range attrs {
		if value == "https://user:secret@example.com" {
			t.Errorf("attribute %s holds a query argument", key)
		}
	}
}
