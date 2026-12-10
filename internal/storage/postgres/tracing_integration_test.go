package postgres

import (
	"context"
	"os"
	"testing"
	"time"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

// Checks that the tracer is wired into connections opened through Open and
// that database/sql passes the context through to pgx.
func TestOpenTracesQueriesInsideTrace(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL is not set; skipping PostgreSQL integration tests")
	}

	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	db, err := Open(ctx, dsn, provider)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer db.Close()

	// Outside a trace: no span.
	if _, err := db.ExecContext(ctx, "SELECT 1"); err != nil {
		t.Fatalf("query outside trace: %v", err)
	}

	traceCtx, parent := provider.Tracer("test").Start(ctx, "request")
	var one int
	if err := db.QueryRowContext(traceCtx, "SELECT $1::int", 1).Scan(&one); err != nil {
		t.Fatalf("query inside trace: %v", err)
	}
	parent.End()

	var queries []sdktrace.ReadOnlySpan
	for _, span := range recorder.Ended() {
		if span.Name() == "SELECT" {
			queries = append(queries, span)
		}
	}

	if len(queries) != 1 {
		t.Fatalf("query spans = %d, want 1 (only the query inside the trace)", len(queries))
	}
	if queries[0].Parent().SpanID() != parent.SpanContext().SpanID() {
		t.Error("query span is not a child of the request span")
	}
}
