package worker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel/trace"

	"github.com/askii12/api-observatory/internal/domain"
)

type MonitorHandler interface {
	Handle(ctx context.Context, monitor domain.Monitor) error
}
type Worker struct {
	config    Config
	scheduler domain.MonitorScheduler
	handler   MonitorHandler
	logger    *slog.Logger
	metrics   *Metrics
	tracer    trace.Tracer

	// lastPoll is the Unix time in nanoseconds when the poll loop last
	// completed a poll; see CheckHealth.
	lastPoll atomic.Int64
}

// New creates a worker. A nil logger falls back to slog.Default(), and nil
// metrics to collectors that are not exported.
func New(
	config Config,
	scheduler domain.MonitorScheduler,
	handler MonitorHandler,
	logger *slog.Logger,
	metrics *Metrics,
) (*Worker, error) {
	if err := config.Validate(); err != nil {
		return nil, fmt.Errorf("validate worker config: %w", err)
	}

	if scheduler == nil {
		return nil, errors.New("monitor scheduler must not be nil")
	}

	if handler == nil {
		return nil, errors.New("monitor handler must not be nil")
	}

	if logger == nil {
		logger = slog.Default()
	}

	if metrics == nil {
		metrics = NewMetrics(nil)
	}

	w := &Worker{
		config:    config,
		scheduler: scheduler,
		handler:   handler,
		logger:    logger.With("worker_id", config.WorkerID, "location", config.Location),
		metrics:   metrics,
		tracer:    defaultTracer(),
	}
	metrics.info.WithLabelValues(config.Location).Set(1)
	// Count startup as activity, so the worker is healthy before its first
	// poll completes.
	w.recordPoll(time.Now())

	return w, nil
}

// cleanupTimeout bounds Complete and Release. They are single-row updates,
// so they get their own short deadline, independent of any cancellation.
const cleanupTimeout = 5 * time.Second

// Run polls for due monitors until the context is cancelled.
// The first poll happens immediately.
//
// A failed poll (for example, PostgreSQL being temporarily unavailable) is
// logged and retried on the next tick: a long-running worker must survive
// transient errors instead of exiting.
//
// Shutdown is graceful: once ctx is cancelled, no new monitors are claimed,
// and in-flight probes get up to ShutdownTimeout to finish and save their
// results. Probes still running after that are cancelled and their leases
// released. Run returns nil after shutdown.
func (w *Worker) Run(ctx context.Context) error {
	workCtx, stopWork := w.drainContext(ctx)
	defer stopWork()

	ticker := time.NewTicker(w.config.PollInterval)
	defer ticker.Stop()

	for {
		if err := w.poll(ctx, workCtx); err != nil && ctx.Err() == nil {
			w.logger.ErrorContext(ctx, "poll due monitors failed", "error", err)
		}
		w.recordPoll(time.Now())

		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

// drainContext returns the context probes run on. Unlike ctx, it is not
// cancelled when shutdown starts, but ShutdownTimeout later, so in-flight
// probes can finish.
//
// The returned stop function cancels the context and waits for the watcher
// goroutine to exit, so nothing outlives Run.
func (w *Worker) drainContext(
	ctx context.Context,
) (context.Context, func()) {
	workCtx, cancelWork := context.WithCancel(context.WithoutCancel(ctx))
	watcherDone := make(chan struct{})

	go func() {
		defer close(watcherDone)

		select {
		case <-ctx.Done():
		case <-workCtx.Done():
			return // Run returned without a shutdown signal.
		}

		w.logger.Info(
			"shutdown requested, waiting for in-flight probes",
			"timeout", w.config.ShutdownTimeout,
		)

		timer := time.NewTimer(w.config.ShutdownTimeout)
		defer timer.Stop()

		select {
		case <-timer.C:
			w.logger.Warn("shutdown timeout exceeded, cancelling in-flight probes")
			cancelWork()
		case <-workCtx.Done():
			// Run returned: all in-flight probes have finished.
		}
	}()

	return workCtx, func() {
		cancelWork()
		<-watcherDone
	}
}

// poll claims due monitors and processes them. Claiming uses claimCtx, so no
// monitors are claimed once shutdown starts; probes run on workCtx (see
// drainContext). poll returns an error only when claiming fails; failures of
// individual monitors are logged by processBatch.
func (w *Worker) poll(claimCtx, workCtx context.Context) error {
	// Never claim more monitors than we can process immediately.
	limit := w.config.BatchSize
	if limit > w.config.Concurrency {
		limit = w.config.Concurrency
	}

	monitors, err := w.scheduler.ClaimDue(
		claimCtx,
		w.config.WorkerID,
		limit,
		w.config.LeaseDuration,
	)
	if err != nil {
		w.metrics.claimErrors.Inc()
		return fmt.Errorf("claim due monitors: %w", err)
	}

	w.metrics.claimed.Add(float64(len(monitors)))

	if len(monitors) == 0 {
		return nil
	}

	if len(monitors) > limit {
		return fmt.Errorf(
			"claimer returned %d monitors, limit was %d",
			len(monitors),
			limit,
		)
	}

	w.processBatch(workCtx, monitors)
	return nil
}

// processBatch processes claimed monitors concurrently and waits for all of
// them. Failures are isolated per monitor: they are logged and never abort
// the batch or the worker.
func (w *Worker) processBatch(ctx context.Context, monitors []domain.Monitor) {
	var wg sync.WaitGroup

	for _, monitor := range monitors {
		w.metrics.inFlight.Inc()

		wg.Go(func() {
			defer w.metrics.inFlight.Dec()

			w.traceMonitor(ctx, monitor)
		})
	}

	wg.Wait()
}

// processMonitor runs the handler for one claimed monitor and settles its
// lease: Complete on success, Release with a retry after PollInterval on
// failure.
//
// Lease cleanup runs on a context detached from ctx, so that a probe cancelled
// by shutdown still returns its monitor to the queue instead of leaving it
// leased until expiry.
func (w *Worker) processMonitor(
	ctx context.Context,
	monitor domain.Monitor,
) error {
	handleErr := w.handler.Handle(ctx, monitor)

	cleanupCtx, cancel := context.WithTimeout(
		context.WithoutCancel(ctx),
		cleanupTimeout,
	)
	defer cancel()

	if handleErr == nil {
		if err := w.scheduler.Complete(
			cleanupCtx,
			monitor.ID,
			w.config.WorkerID,
		); err != nil {
			return fmt.Errorf("complete monitor: %w", err)
		}

		return nil
	}

	// The monitor was deleted while being probed: its result has nowhere to
	// go, and there is no lease left to release. Expected, not a failure.
	if errors.Is(handleErr, domain.ErrNotFound) {
		w.metrics.discarded.Inc()
		w.logger.InfoContext(
			ctx,
			"monitor deleted during probe, result discarded",
			"monitor_id", monitor.ID,
		)
		return nil
	}

	// A handler interrupted by worker shutdown is expected, not a failure.
	stoppedByShutdown := ctx.Err() != nil && errors.Is(handleErr, ctx.Err())

	releaseErr := w.scheduler.Release(
		cleanupCtx,
		monitor.ID,
		w.config.WorkerID,
		w.config.PollInterval,
	)

	switch {
	case releaseErr == nil && stoppedByShutdown:
		return nil
	case releaseErr == nil:
		return fmt.Errorf("handle monitor: %w", handleErr)
	case stoppedByShutdown:
		return fmt.Errorf("release monitor: %w", releaseErr)
	default:
		return errors.Join(
			fmt.Errorf("handle monitor: %w", handleErr),
			fmt.Errorf("release monitor: %w", releaseErr),
		)
	}
}

// logMonitorError logs a per-monitor failure. A lost lease is logged as a
// warning: the lease expired, another worker took the monitor over, or the
// monitor was deleted while being probed. This attempt is void, but nothing
// is wrong with the worker, and the monitor will be scheduled again.
func (w *Worker) logMonitorError(
	ctx context.Context,
	monitor domain.Monitor,
	err error,
) {
	level, reason := slog.LevelError, failureError
	if errors.Is(err, domain.ErrLeaseLost) {
		level, reason = slog.LevelWarn, failureLeaseLost
	}
	w.metrics.failures.WithLabelValues(reason).Inc()

	w.logger.Log(
		ctx,
		level,
		"process monitor failed",
		"monitor_id", monitor.ID,
		"error", err,
		traceIDAttr(ctx),
	)
}

func (w *Worker) recordPoll(now time.Time) {
	w.lastPoll.Store(now.UnixNano())
	w.metrics.lastPoll.Set(float64(now.UnixNano()) / float64(time.Second))
}

// staleAfter is how long the poll loop may go without completing a poll
// before CheckHealth reports it stuck. One poll waits up to PollInterval for
// its tick, then claims and processes a batch; processing is bounded by the
// probe timeout, which LeaseDuration exceeds (see MinLeaseDuration).
func (w *Worker) staleAfter() time.Duration {
	return w.config.PollInterval + w.config.LeaseDuration
}

// CheckHealth reports an error if the poll loop has not completed a poll
// within PollInterval + LeaseDuration of now, for example because a database
// call hangs. Failed polls still count as activity: a worker that keeps
// retrying while PostgreSQL is down is alive, and restarting it would not
// help.
func (w *Worker) CheckHealth(now time.Time) error {
	last := time.Unix(0, w.lastPoll.Load())
	if idle := now.Sub(last); idle > w.staleAfter() {
		return fmt.Errorf(
			"no poll completed for %s (limit %s)",
			idle.Round(time.Second),
			w.staleAfter(),
		)
	}
	return nil
}
