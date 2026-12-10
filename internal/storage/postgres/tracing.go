package postgres

import (
	"context"
	"strings"

	"github.com/jackc/pgx/v5"
	"go.opentelemetry.io/otel/codes"
	semconv "go.opentelemetry.io/otel/semconv/v1.45.0"
	"go.opentelemetry.io/otel/trace"
)

const tracerName = "github.com/askii12/api-observatory/internal/storage/postgres"

// queryTracer creates a client span for each query (pgx.QueryTracer), which
// covers everything the repositories run through database/sql, BEGIN and
// COMMIT included.
//
// Only queries inside an existing trace get a span. Root spans for the
// worker's claim polls (every few seconds) and for migrations would flood
// the tracing backend with one-span traces nobody looks at.
//
// The span carries the SQL text, which is parameterized: argument values,
// such as monitor URLs that may hold credentials, are never recorded.
type queryTracer struct {
	tracer trace.Tracer
}

func newQueryTracer(provider trace.TracerProvider) *queryTracer {
	return &queryTracer{tracer: provider.Tracer(tracerName)}
}

// querySpanKey marks a context that holds a span started by queryTracer, so
// TraceQueryEnd never ends the caller's span when no query span was started.
type querySpanKey struct{}

func (t *queryTracer) TraceQueryStart(
	ctx context.Context,
	_ *pgx.Conn,
	data pgx.TraceQueryStartData,
) context.Context {
	if !trace.SpanContextFromContext(ctx).IsValid() {
		return ctx
	}

	operation := operationName(data.SQL)

	ctx, span := t.tracer.Start(
		ctx,
		operation,
		trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(
			semconv.DBSystemNamePostgreSQL,
			semconv.DBOperationName(operation),
			semconv.DBQueryText(data.SQL),
		),
	)

	return context.WithValue(ctx, querySpanKey{}, span)
}

func (t *queryTracer) TraceQueryEnd(
	ctx context.Context,
	_ *pgx.Conn,
	data pgx.TraceQueryEndData,
) {
	span, ok := ctx.Value(querySpanKey{}).(trace.Span)
	if !ok {
		return
	}
	defer span.End()

	// sql.ErrNoRows is not reported here: pgx returns it from Scan, after
	// the query has ended without error.
	if data.Err != nil {
		span.RecordError(data.Err)
		span.SetStatus(codes.Error, "query failed")
	}
}

// operationName returns the SQL command, such as SELECT or UPDATE, used as
// the span name. Names stay few and stable, unlike the full query text.
func operationName(sql string) string {
	command, _, _ := strings.Cut(strings.TrimSpace(sql), " ")
	command, _, _ = strings.Cut(command, "\n")
	if command == "" {
		return "query"
	}
	return strings.ToUpper(command)
}
