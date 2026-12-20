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

// RuleInterval is how often the rule loop runs: SLO burn rates (ADR-0009),
// latency anomalies (ADR-0010) and certificate expiry (ADR-0017).
const RuleInterval = time.Minute

// RuleStore is the database side of the rule loop (postgres.RuleStore).
type RuleStore interface {
	// TryLock takes the cluster-wide rule lock; ok is false if another
	// worker holds it.
	TryLock(ctx context.Context) (unlock func(), ok bool, err error)
	ListBurnCandidates(ctx context.Context, now time.Time) ([]domain.BurnCandidate, error)
	BaselinesComputedAt(ctx context.Context) (at time.Time, ok bool, err error)
	RefreshLatencyBaselines(ctx context.Context, now time.Time) (int, error)
	ListAnomalyCandidates(ctx context.Context, now time.Time) ([]domain.AnomalyCandidate, error)
	// ListTLSCandidates lists monitors to check for an expiring
	// certificate (ADR-0017).
	ListTLSCandidates(ctx context.Context, now time.Time) ([]domain.TLSCandidate, error)
	Apply(ctx context.Context, d domain.RuleDecision, at time.Time) (domain.IncidentChange, error)
	// RefreshDailyChecks recomputes yesterday's and today's daily check
	// counts for the status page (ADR-0013).
	RefreshDailyChecks(ctx context.Context, now time.Time) (int, error)
	// QueueReminders queues the reminders that are due (ADR-0023) and
	// returns how many incidents were reminded and notifications queued.
	QueueReminders(ctx context.Context, now time.Time) (incidents, notifications int, err error)
}

// RuleEvaluator opens and resolves SLO burn-rate (ADR-0009), latency
// anomaly (ADR-0010) and TLS certificate expiry (ADR-0017) incidents,
// queues reminders of open down incidents (ADR-0023), and refreshes
// latency baselines hourly.
// It runs in every worker process; the one holding the lock evaluates and
// the others skip the round.
type RuleEvaluator struct {
	store   RuleStore
	logger  *slog.Logger
	metrics *Metrics
	tracer  trace.Tracer
	now     func() time.Time
	// lastRefresh is when this evaluator last refreshed baselines, so a
	// refresh that stores none (no monitor has enough checks) is not
	// repeated every round.
	lastRefresh time.Time
	// lastDailyRefresh is when this evaluator last refreshed daily check
	// counts. Several workers may each refresh: the refresh is idempotent.
	lastDailyRefresh time.Time
}

func NewRuleEvaluator(store RuleStore, logger *slog.Logger, metrics *Metrics) (*RuleEvaluator, error) {
	if store == nil {
		return nil, errors.New("burn-rate store must not be nil")
	}
	if logger == nil {
		return nil, errors.New("logger must not be nil")
	}
	if metrics == nil {
		metrics = NewMetrics(nil)
	}
	return &RuleEvaluator{store: store, logger: logger, metrics: metrics, tracer: defaultTracer(), now: time.Now}, nil
}

// Run evaluates at once and then every RuleInterval until ctx is
// cancelled. A failed round is logged and retried at the next interval.
func (e *RuleEvaluator) Run(ctx context.Context) {
	ticker := time.NewTicker(RuleInterval)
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

func (e *RuleEvaluator) evaluate(ctx context.Context) (err error) {
	unlock, ok, err := e.store.TryLock(ctx)
	if err != nil {
		e.metrics.ruleRuns.WithLabelValues(ruleRunError).Inc()
		return err
	}
	if !ok {
		e.metrics.ruleRuns.WithLabelValues(ruleRunSkipped).Inc()
		return nil
	}
	defer unlock()

	ctx, span := e.tracer.Start(ctx, "evaluate rules", trace.WithNewRoot())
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

	// One monitor or rule failing must not hold back the others.
	var failed error
	changes := 0
	apply := func(d domain.RuleDecision) {
		applied, err := e.apply(ctx, d, now)
		if err != nil {
			failed = errors.Join(failed, err)
		} else if applied {
			changes++
		}
	}

	burn, err := e.store.ListBurnCandidates(ctx, now)
	if err != nil {
		failed = errors.Join(failed, err)
	}
	for _, candidate := range burn {
		for _, decision := range domain.EvaluateBurn(candidate) {
			apply(decision)
		}
	}

	// A failed refresh keeps the previous baselines, which stay usable
	// for domain.MaxBaselineAge.
	if err := e.refreshBaselines(ctx, now); err != nil {
		failed = errors.Join(failed, err)
	}
	if err := e.refreshDailyChecks(ctx, now); err != nil {
		failed = errors.Join(failed, err)
	}
	anomalies, err := e.store.ListAnomalyCandidates(ctx, now)
	if err != nil {
		failed = errors.Join(failed, err)
	}
	for _, candidate := range anomalies {
		if decision := domain.EvaluateAnomaly(candidate, now); decision != nil {
			apply(*decision)
		}
	}

	tlsCandidates, err := e.store.ListTLSCandidates(ctx, now)
	if err != nil {
		failed = errors.Join(failed, err)
	}
	for _, candidate := range tlsCandidates {
		if decision := domain.EvaluateTLSExpiry(candidate, now); decision != nil {
			apply(*decision)
		}
	}

	reminded, err := e.queueReminders(ctx, now)
	if err != nil {
		failed = errors.Join(failed, err)
	}

	span.SetAttributes(
		attribute.Int("rules.burn_candidates", len(burn)),
		attribute.Int("rules.reminders", reminded),
		attribute.Int("rules.anomaly_candidates", len(anomalies)),
		attribute.Int("rules.tls_candidates", len(tlsCandidates)),
		attribute.Int("rules.changes", changes),
	)

	if failed != nil {
		e.metrics.ruleRuns.WithLabelValues(ruleRunError).Inc()
		return failed
	}
	e.metrics.ruleRuns.WithLabelValues(ruleRunCompleted).Inc()
	e.metrics.ruleDuration.Observe(time.Since(started).Seconds())
	return nil
}

func (e *RuleEvaluator) apply(ctx context.Context, d domain.RuleDecision, now time.Time) (bool, error) {
	change, err := e.store.Apply(ctx, d, now)
	if errors.Is(err, domain.ErrNotFound) {
		// Deleted since it was listed: its incidents went with it.
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("%s %s incident for monitor %s: %w", d.Transition, d.Kind, d.MonitorID, err)
	}
	if change.Suppressed {
		e.metrics.suppressed.WithLabelValues(string(d.Kind)).Inc()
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
		attrs = append(attrs, "reason", d.Description)
	}
	e.logger.InfoContext(ctx, "incident "+string(change.Transition), attrs...)
	return true, nil
}

// queueReminders queues the reminders that are due and logs each round
// that queued any.
func (e *RuleEvaluator) queueReminders(ctx context.Context, now time.Time) (int, error) {
	incidents, notifications, err := e.store.QueueReminders(ctx, now)
	if err != nil {
		return 0, err
	}
	if incidents > 0 {
		e.metrics.reminders.Add(float64(incidents))
		e.logger.InfoContext(ctx, "incident reminders queued", "incidents", incidents, "notifications", notifications, traceIDAttr(ctx))
	}
	return incidents, nil
}

// refreshBaselines recomputes latency baselines when they are
// domain.BaselineRefreshInterval old, or missing.
func (e *RuleEvaluator) refreshBaselines(ctx context.Context, now time.Time) error {
	if !e.lastRefresh.IsZero() && now.Sub(e.lastRefresh) < domain.BaselineRefreshInterval {
		return nil
	}
	// Another worker may have held the lock and refreshed them.
	at, ok, err := e.store.BaselinesComputedAt(ctx)
	if err != nil {
		e.metrics.baselineRefreshes.WithLabelValues(ruleRunError).Inc()
		return err
	}
	if ok && now.Sub(at) < domain.BaselineRefreshInterval {
		return nil
	}

	started := time.Now()
	stored, err := e.store.RefreshLatencyBaselines(ctx, now)
	if err != nil {
		e.metrics.baselineRefreshes.WithLabelValues(ruleRunError).Inc()
		return err
	}
	e.lastRefresh = now
	e.metrics.baselineRefreshes.WithLabelValues(ruleRunCompleted).Inc()
	e.metrics.baselineDuration.Observe(time.Since(started).Seconds())
	e.logger.InfoContext(ctx, "latency baselines refreshed", "baselines", stored, "duration", time.Since(started))
	return nil
}

// refreshDailyChecks recomputes daily check counts every
// domain.DailyChecksRefreshInterval.
func (e *RuleEvaluator) refreshDailyChecks(ctx context.Context, now time.Time) error {
	if !e.lastDailyRefresh.IsZero() && now.Sub(e.lastDailyRefresh) < domain.DailyChecksRefreshInterval {
		return nil
	}
	if _, err := e.store.RefreshDailyChecks(ctx, now); err != nil {
		e.metrics.dailyRefreshes.WithLabelValues(ruleRunError).Inc()
		return err
	}
	e.lastDailyRefresh = now
	e.metrics.dailyRefreshes.WithLabelValues(ruleRunCompleted).Inc()
	return nil
}
