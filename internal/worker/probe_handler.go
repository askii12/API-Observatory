package worker

import (
	"context"
	"errors"
	"fmt"

	"github.com/askii12/api-observatory/internal/domain"
	"github.com/askii12/api-observatory/internal/probe"
)

type ProbeHandler struct {
	engine  probe.Engine
	results domain.ProbeResultRepository
}

func NewProbeHandler(
	engine probe.Engine,
	results domain.ProbeResultRepository,
) (*ProbeHandler, error) {
	if engine == nil {
		return nil, errors.New("probe engine must not be nil")
	}

	if results == nil {
		return nil, errors.New("probe result repository must not be nil")
	}

	return &ProbeHandler{
		engine:  engine,
		results: results,
	}, nil
}

func (h *ProbeHandler) Handle(
	ctx context.Context,
	monitor domain.Monitor,
) error {
	result := h.engine.Check(ctx, monitor)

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
