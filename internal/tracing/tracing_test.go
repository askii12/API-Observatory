package tracing

import (
	"context"
	"log/slog"
	"testing"

	"go.opentelemetry.io/otel"

	"github.com/askii12/api-observatory/internal/config"
)

func TestSetupDisabledKeepsNoopProvider(t *testing.T) {
	before := otel.GetTracerProvider()

	shutdown, err := Setup(context.Background(), config.Tracing{}, "test", slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatalf("Setup() error = %v", err)
	}
	if err := shutdown(context.Background()); err != nil {
		t.Errorf("shutdown() error = %v", err)
	}

	if otel.GetTracerProvider() != before {
		t.Error("disabled Setup replaced the global tracer provider")
	}

	_, span := otel.Tracer("test").Start(context.Background(), "span")
	if span.SpanContext().IsValid() {
		t.Error("disabled tracing produced a valid span context")
	}
	span.End()
}

func TestSetupEnabledInstallsProvider(t *testing.T) {
	// Nothing listens here; the exporter is created lazily and only fails
	// when spans are flushed, which this test does not do.
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "http://127.0.0.1:1")
	t.Setenv("OTEL_SERVICE_NAME", "overridden")

	before := otel.GetTracerProvider()
	t.Cleanup(func() { otel.SetTracerProvider(before) })

	shutdown, err := Setup(context.Background(), config.Tracing{Enabled: true}, "api-observatory-test", slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatalf("Setup() error = %v", err)
	}

	_, span := otel.Tracer("test").Start(context.Background(), "span")
	if !span.SpanContext().IsValid() {
		t.Error("enabled tracing produced an invalid span context")
	}
	// Not ended: shutdown must not try to export to the unreachable
	// endpoint.

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_ = shutdown(ctx)
}
