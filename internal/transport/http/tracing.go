package httptransport

import (
	"net/http"
	"strings"

	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	semconv "go.opentelemetry.io/otel/semconv/v1.43.0"
	"go.opentelemetry.io/otel/trace"
)

const tracerName = "github.com/askii12/api-observatory/internal/transport/http"

// Trace starts a server span for each request and stores it in the request
// context, continuing the caller's trace if the request carries a W3C
// traceparent header.
//
// It must be the outermost middleware, so RequestLogger can add the trace ID
// to its records. The span is named after the method until Instrument, which
// sees the matched route, renames it (see nameSpan).
func Trace(provider trace.TracerProvider, next http.Handler) http.Handler {
	tracer := provider.Tracer(tracerName)
	propagator := propagation.TraceContext{}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := propagator.Extract(r.Context(), propagation.HeaderCarrier(r.Header))

		ctx, span := tracer.Start(
			ctx,
			r.Method,
			trace.WithSpanKind(trace.SpanKindServer),
			trace.WithAttributes(
				semconv.HTTPRequestMethodKey.String(r.Method),
				semconv.URLPath(r.URL.Path),
			),
		)
		defer span.End()

		recorder := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(recorder, r.WithContext(ctx))

		span.SetAttributes(semconv.HTTPResponseStatusCode(recorder.status))
		// Per OpenTelemetry conventions, only 5xx marks a server span as
		// failed: 4xx responses are the client's problem.
		if recorder.status >= http.StatusInternalServerError {
			span.SetStatus(codes.Error, http.StatusText(recorder.status))
		}
	})
}

// nameSpan names the request's span after the matched route pattern, such as
// "GET /api/v1/monitors/{id}", and records it as http.route. Raw paths are
// not used as names: every monitor ID would create a different span name.
func nameSpan(r *http.Request, route string) {
	span := trace.SpanFromContext(r.Context())
	if !span.IsRecording() {
		return
	}

	if route == unmatchedRoute {
		span.SetName(r.Method)
		return
	}

	span.SetName(route)

	// A ServeMux pattern may start with a method ("GET /path").
	if _, path, found := strings.Cut(route, " "); found {
		route = path
	}
	span.SetAttributes(semconv.HTTPRoute(route))
}
