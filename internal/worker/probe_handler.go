package worker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/askii12/api-observatory/internal/domain"
	"github.com/askii12/api-observatory/internal/probe"
)

type ProbeHandler struct {
	engine  probe.Engine
	results domain.ProbeRecorder
	// location is recorded with every result (ADR-0011).
	location string
	metrics  *Metrics
	tracer   trace.Tracer
	// logger is slog.Default(), which cmd/worker configures; tests replace it.
	logger *slog.Logger
}

// NewProbeHandler creates a handler that probes a monitor and saves the
// result as checked from location. Nil metrics fall back to collectors that are not exported.
func NewProbeHandler(
	engine probe.Engine,
	results domain.ProbeRecorder,
	location string,
	metrics *Metrics,
) (*ProbeHandler, error) {
	if engine == nil {
		return nil, errors.New("probe engine must not be nil")
	}

	if results == nil {
		return nil, errors.New("probe recorder must not be nil")
	}

	if !domain.ValidLocation(location) {
		return nil, fmt.Errorf("invalid location %q", location)
	}

	if metrics == nil {
		metrics = NewMetrics(nil)
	}

	return &ProbeHandler{
		engine:   engine,
		results:  results,
		location: location,
		metrics:  metrics,
		tracer:   defaultTracer(),
		logger:   slog.Default(),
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
	result.Location = h.location

	change, err := h.results.Record(ctx, result)
	if err != nil {
		return fmt.Errorf(
			"save probe result for monitor %s: %w",
			monitor.ID,
			err,
		)
	}

	if change.Suppressed {
		h.metrics.suppressed.WithLabelValues(string(domain.IncidentKindDown)).Inc()
	}

	if change.Transition != domain.IncidentUnchanged {
		h.metrics.incidents.WithLabelValues(string(domain.IncidentKindDown), string(change.Transition)).Inc()
		// The change is part of the "process monitor" trace, next to the
		// queries that made it.
		trace.SpanFromContext(ctx).SetAttributes(
			attribute.String("incident.transition", string(change.Transition)),
			attribute.String("incident.id", change.IncidentID),
			attribute.Int("incident.notifications", change.Notifications),
		)

		h.logger.InfoContext(
			ctx,
			"incident "+string(change.Transition),
			"incident_id", change.IncidentID,
			"notifications", change.Notifications,
			"monitor_id", monitor.ID,
			"monitor_name", monitor.Name,
			"location", h.location,
			traceIDAttr(ctx),
		)
	}

	return nil
}
