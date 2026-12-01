package worker

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/askii12/api-observatory/internal/domain"
)

type MonitorHandler interface {
	Handle(ctx context.Context, monitor domain.Monitor) error
}
type Worker struct {
	config    Config
	scheduler domain.MonitorScheduler
	handler   MonitorHandler
}

func New(
	config Config,
	scheduler domain.MonitorScheduler,
	handler MonitorHandler,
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

	return &Worker{
		config:    config,
		scheduler: scheduler,
		handler:   handler,
	}, nil
}

// Run polls for due monitors until the context is cancelled.
// The first poll happens immediately.
func (w *Worker) Run(ctx context.Context) error {
	ticker := time.NewTicker(w.config.PollInterval)
	defer ticker.Stop()

	for {
		if err := w.poll(ctx); err != nil {
			if ctx.Err() != nil && errors.Is(err, ctx.Err()) {
				return nil
			}
			return fmt.Errorf("worker poll: %w", err)
		}

		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

func (w *Worker) poll(ctx context.Context) error {
	// Never claim more monitors than we can process immediately.
	limit := w.config.BatchSize
	if limit > w.config.Concurrency {
		limit = w.config.Concurrency
	}

	monitors, err := w.scheduler.ClaimDue(
		ctx,
		w.config.WorkerID,
		limit,
		w.config.LeaseDuration,
	)
	if err != nil {
		return fmt.Errorf("claim due monitors: %w", err)
	}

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

	return w.processBatch(ctx, monitors)
}

func (w *Worker) processBatch(ctx context.Context, monitors []domain.Monitor) error {
	var wg sync.WaitGroup
	errs := make(chan error, len(monitors))

	for _, monitor := range monitors {
		monitor := monitor

		wg.Add(1)
		go func() {
			defer wg.Done()

			handleErr := w.handler.Handle(ctx, monitor)

			// Cleanup должен выполняться даже после отмены основного context.
			cleanupCtx, cancel := context.WithTimeout(
				context.WithoutCancel(ctx),
				w.config.ShutdownTimeout,
			)
			defer cancel()

			if handleErr != nil {
				releaseErr := w.scheduler.Release(
					cleanupCtx,
					monitor.ID,
					w.config.WorkerID,
					w.config.PollInterval,
				)

				if releaseErr != nil {
					releaseError := fmt.Errorf(
						"release monitor %s: %w",
						monitor.ID,
						releaseErr,
					)

					// Если handler остановился из-за shutdown,
					// не добавляем ожидаемую ошибку отмены.
					if ctx.Err() != nil && errors.Is(handleErr, ctx.Err()) {
						errs <- releaseError
						return
					}

					errs <- errors.Join(
						fmt.Errorf("handle monitor %s: %w", monitor.ID, handleErr),
						releaseError,
					)
					return
				}

				// Handler отменён вместе с worker, lease успешно освобождён:
				// это штатное завершение.
				if ctx.Err() != nil && errors.Is(handleErr, ctx.Err()) {
					return
				}

				errs <- fmt.Errorf("handle monitor %s: %w", monitor.ID, handleErr)
				return
			}

			if err := w.scheduler.Complete(
				cleanupCtx,
				monitor.ID,
				w.config.WorkerID,
			); err != nil {
				errs <- fmt.Errorf("complete monitor %s: %w", monitor.ID, err)
			}
		}()
	}

	wg.Wait()
	close(errs)

	var batchErrors []error
	for err := range errs {
		batchErrors = append(batchErrors, err)
	}

	return errors.Join(batchErrors...)
}
