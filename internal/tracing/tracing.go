// Package tracing sets up OpenTelemetry tracing for a process.
//
// Tracing is off unless an OTLP endpoint is configured (see config.Tracing).
// When it is off, the global tracer provider stays OpenTelemetry's no-op
// provider: instrumented code still runs, and spans cost almost nothing.
//
// The HTTP middleware and postgres.Open take a trace.TracerProvider, and entry
// points pass otel.GetTracerProvider(). The worker, whose constructor already
// takes many arguments, uses the global provider directly, and its tests set
// a recording tracer on the struct.
package tracing

import (
	"context"
	"fmt"
	"log/slog"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.45.0"

	"github.com/askii12/api-observatory/internal/config"
)

// Setup installs the global tracer provider and W3C trace context
// propagation. serviceName is the default service.name; OTEL_SERVICE_NAME
// overrides it.
//
// The returned function flushes buffered spans and stops the exporter; call
// it once the process has finished its work, with a deadline.
func Setup(
	ctx context.Context,
	cfg config.Tracing,
	serviceName string,
	logger *slog.Logger,
) (shutdown func(context.Context) error, err error) {
	if !cfg.Enabled {
		return func(context.Context) error { return nil }, nil
	}

	// Reads OTEL_EXPORTER_OTLP_* (endpoint, headers, timeout) itself.
	exporter, err := otlptracehttp.New(ctx)
	if err != nil {
		return nil, fmt.Errorf("create OTLP trace exporter: %w", err)
	}

	res, err := resource.Merge(
		resource.Default(),
		resource.NewSchemaless(semconv.ServiceName(serviceName)),
	)
	if err != nil {
		return nil, fmt.Errorf("build trace resource: %w", err)
	}
	// Applied last, so OTEL_SERVICE_NAME and OTEL_RESOURCE_ATTRIBUTES win.
	if res, err = resource.Merge(res, envResource(ctx)); err != nil {
		return nil, fmt.Errorf("build trace resource: %w", err)
	}

	// The SDK reads OTEL_TRACES_SAMPLER; the default samples every trace
	// unless the caller's trace context says otherwise.
	provider := sdktrace.NewTracerProvider(
		sdktrace.WithBatcher(exporter),
		sdktrace.WithResource(res),
	)

	otel.SetTracerProvider(provider)
	otel.SetTextMapPropagator(propagation.TraceContext{})
	// Export failures (collector down) must not break the process; they are
	// reported through the process logger instead of the default stderr log.
	otel.SetErrorHandler(otel.ErrorHandlerFunc(func(err error) {
		logger.Warn("opentelemetry error", "error", err)
	}))

	return provider.Shutdown, nil
}

func envResource(ctx context.Context) *resource.Resource {
	res, err := resource.New(ctx, resource.WithFromEnv())
	if err != nil {
		// Malformed OTEL_RESOURCE_ATTRIBUTES: keep the defaults.
		return resource.Empty()
	}
	return res
}
