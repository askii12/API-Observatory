package worker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/askii12/api-observatory/internal/domain"
)

// BurnRateInterval is how often burn-rate alerts are evaluated (ADR-0009).
const BurnRateInterval = time.Minute

// BurnRateStore is the database side of the burn-rate loop
// (postgres.BurnRateStore).
type BurnRateStore interface {
	// TryLock takes the cluster-wide burn-rate lock; ok is false if another
	// worker holds it.
	TryLock(ctx context.Context) (unlock func(), ok bool, err error)
	ListCandidates(ctx context.Context, now time.Time) ([]domain.BurnCandidate, error)
	Apply(ctx context.Context, d domain.BurnDecision, at time.Time) (domain.IncidentChange, error)
}

// BurnRateEvaluator opens and resolves SLO burn-rate incidents (ADR-0009).
// It runs in every worker process; the one holding the lock evaluates and
// the others skip the round.
type BurnRateEvaluator struct {
	store   BurnRateStore
	logger  *slog.Logger
	metrics *Metrics
	tracer  trace.Tracer
	now     func() time.Time
}

func NewBurnRateEvaluator(store BurnRateStore, logger *slog.Logger, metrics *Metrics) (*BurnRateEvaluator, error) {
	if store == nil {
		return nil, errors.New("burn-rate store must not be nil")
	}
	if logger == nil {
		return nil, errors.New("logger must not be nil")
	}
	if metrics == nil {
		metrics = NewMetrics(nil)
	}
	return &BurnRateEvaluator{store: store, logger: logger, metrics: metrics, tracer: defaultTracer(), now: time.Now}, nil
}

// Run evaluates at once and then every BurnRateInterval until ctx is
// cancelled. A failed round is logged and retried at the next interval.
func (e *BurnRateEvaluator) Run(ctx context.Context) {
	ticker := time.NewTicker(BurnRateInterval)
	defer ticker.Stop()

	for {
		if err := e.evaluate(ctx); err != nil && ctx.Err() == nil {
			e.logger.ErrorContext(ctx, "evaluate burn-rate alerts failed", "error", err)
		}

		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (e *BurnRateEvaluator) evaluate(ctx context.Context) (err error) {
	unlock, ok, err := e.store.TryLock(ctx)
	if err != nil {
		e.metrics.burnRuns.WithLabelValues(burnRunError).Inc()
		return err
	}
	if !ok {
		e.metrics.burnRuns.WithLabelValues(burnRunSkipped).Inc()
		return nil
	}
	defer unlock()

	ctx, span := e.tracer.Start(ctx, "evaluate burn rates", trace.WithNewRoot())
	defer func() {
		if err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
		}
		span.End()
	}()

	started := time.Now()
	// Whole seconds, like the SLO report: the windows end at the same place.
	now := e.now().UTC().Truncate(time.Second)

	candidates, err := e.store.ListCandidates(ctx, now)
	if err != nil {
		e.metrics.burnRuns.WithLabelValues(burnRunError).Inc()
		return err
	}

	changes := 0
	var failed error
	for _, candidate := range candidates {
		for _, decision := range domain.EvaluateBurn(candidate) {
			applied, err := e.apply(ctx, decision, now)
			if err != nil {
				// One monitor's failure must not hold back the others.
				failed = errors.Join(failed, err)
				continue
			}
			if applied {
				changes++
			}
		}
	}
	span.SetAttributes(attribute.Int("burn_rate.candidates", len(candidates)), attribute.Int("burn_rate.changes", changes))

	if failed != nil {
		e.metrics.burnRuns.WithLabelValues(burnRunError).Inc()
		return failed
	}
	e.metrics.burnRuns.WithLabelValues(burnRunCompleted).Inc()
	e.metrics.burnDuration.Observe(time.Since(started).Seconds())
	return nil
}

func (e *BurnRateEvaluator) apply(ctx context.Context, d domain.BurnDecision, now time.Time) (bool, error) {
	change, err := e.store.Apply(ctx, d, now)
	if errors.Is(err, domain.ErrNotFound) {
		// Deleted since it was listed: its incidents went with it.
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("%s %s incident for monitor %s: %w", d.Transition, d.Kind, d.MonitorID, err)
	}
	if change.Transition == domain.IncidentUnchanged {
		return false, nil
	}

	e.metrics.incidents.WithLabelValues(string(d.Kind), string(change.Transition)).Inc()
	attrs := []any{
		"kind", d.Kind,
		"incident_id", change.IncidentID,
		"notifications", change.Notifications,
		"monitor_id", d.MonitorID,
		traceIDAttr(ctx),
	}
	if d.Description != "" {
		attrs = append(attrs, "burn", d.Description)
	}
	e.logger.InfoContext(ctx, "incident "+string(change.Transition), attrs...)
	return true, nil
}
