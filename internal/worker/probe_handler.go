package worker

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.opentelemetry.io/otel/trace"

	"github.com/askii12/api-observatory/internal/domain"
	"github.com/askii12/api-observatory/internal/probe"
)

type ProbeHandler struct {
	engine  probe.Engine
	results domain.ProbeResultRepository
	metrics *Metrics
	tracer  trace.Tracer
}

// NewProbeHandler creates a handler that probes a monitor and saves the
// result. Nil metrics fall back to collectors that are not exported.
func NewProbeHandler(
	engine probe.Engine,
	results domain.ProbeResultRepository,
	metrics *Metrics,
) (*ProbeHandler, error) {
	if engine == nil {
		return nil, errors.New("probe engine must not be nil")
	}

	if results == nil {
		return nil, errors.New("probe result repository must not be nil")
	}

	if metrics == nil {
		metrics = NewMetrics(nil)
	}

	return &ProbeHandler{
		engine:  engine,
		results: results,
		metrics: metrics,
		tracer:  defaultTracer(),
	}, nil
}

func (h *ProbeHandler) Handle(
	ctx context.Context,
	monitor domain.Monitor,
) error {
	started := time.Now()
	result := h.traceProbe(ctx, monitor)
	h.metrics.probeDuration.Observe(time.Since(started).Seconds())
	h.metrics.probes.WithLabelValues(string(result.Status)).Inc()

	if result.MonitorID == "" {
		result.MonitorID = monitor.ID
	}

	if err := h.results.Create(ctx, result); err != nil {
		return fmt.Errorf(
			"save probe result for monitor %s: %w",
			monitor.ID,
			err,
		)
	}

	return nil
}
