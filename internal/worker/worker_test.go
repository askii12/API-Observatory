package worker

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/askii12/api-observatory/internal/domain"
)

type fakeClaimer struct {
	claimFn func(
		ctx context.Context,
		workerID string,
		limit int,
		leaseDuration time.Duration,
	) ([]domain.Monitor, error)

	completeFn func(
		ctx context.Context,
		monitorID string,
		workerID string,
	) error

	releaseFn func(
		ctx context.Context,
		monitorID string,
		workerID string,
		retryAfter time.Duration,
	) error
}

func (f *fakeClaimer) ClaimDue(
	ctx context.Context,
	workerID string,
	limit int,
	leaseDuration time.Duration,
) ([]domain.Monitor, error) {
	return f.claimFn(ctx, workerID, limit, leaseDuration)
}
func (f *fakeClaimer) Complete(
	ctx context.Context,
	monitorID string,
	workerID string,
) error {
	if f.completeFn == nil {
		return nil
	}

	return f.completeFn(ctx, monitorID, workerID)
}

func (f *fakeClaimer) Release(
	ctx context.Context,
	monitorID string,
	workerID string,
	retryAfter time.Duration,
) error {
	if f.releaseFn == nil {
		return nil
	}

	return f.releaseFn(ctx, monitorID, workerID, retryAfter)
}

type fakeHandler struct {
	handleFn func(ctx context.Context, monitor domain.Monitor) error
}

func (f *fakeHandler) Handle(
	ctx context.Context,
	monitor domain.Monitor,
) error {
	return f.handleFn(ctx, monitor)
}

func testConfig() Config {
	return Config{
		WorkerID:        "test-worker",
		PollInterval:    time.Second,
		BatchSize:       10,
		Concurrency:     3,
		LeaseDuration:   time.Minute,
		ShutdownTimeout: 5 * time.Second,
	}
}

func TestNew(t *testing.T) {
	claimer := &fakeClaimer{
		claimFn: func(
			context.Context,
			string,
			int,
			time.Duration,
		) ([]domain.Monitor, error) {
			return nil, nil
		},
	}

	handler := &fakeHandler{
		handleFn: func(context.Context, domain.Monitor) error {
			return nil
		},
	}

	t.Run("creates worker with valid dependencies", func(t *testing.T) {
		worker, err := New(testConfig(), claimer, handler)

		if err != nil {
			t.Fatalf("New() error = %v", err)
		}

		if worker == nil {
			t.Fatal("New() returned nil worker")
		}
	})

	t.Run("rejects nil claimer", func(t *testing.T) {
		_, err := New(testConfig(), nil, handler)

		if err == nil {
			t.Fatal("New() expected error for nil claimer")
		}
	})

	t.Run("rejects nil handler", func(t *testing.T) {
		_, err := New(testConfig(), claimer, nil)

		if err == nil {
			t.Fatal("New() expected error for nil handler")
		}
	})

	t.Run("rejects invalid config", func(t *testing.T) {
		config := testConfig()
		config.Concurrency = 0

		_, err := New(config, claimer, handler)

		if err == nil {
			t.Fatal("New() expected error for invalid config")
		}
	})
}

func TestPollPassesExpectedClaimParameters(t *testing.T) {
	config := testConfig()

	claimer := &fakeClaimer{
		claimFn: func(
			ctx context.Context,
			workerID string,
			limit int,
			leaseDuration time.Duration,
		) ([]domain.Monitor, error) {
			if workerID != config.WorkerID {
				t.Errorf("workerID = %q, want %q", workerID, config.WorkerID)
			}

			if limit != config.Concurrency {
				t.Errorf("limit = %d, want %d", limit, config.Concurrency)
			}

			if leaseDuration != config.LeaseDuration {
				t.Errorf("leaseDuration = %v, want %v", leaseDuration, config.LeaseDuration)
			}

			return nil, nil
		},
	}

	handler := &fakeHandler{
		handleFn: func(context.Context, domain.Monitor) error {
			t.Fatal("handler should not be called for an empty batch")
			return nil
		},
	}

	worker, err := New(config, claimer, handler)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	if err := worker.poll(context.Background()); err != nil {
		t.Fatalf("poll() error = %v", err)
	}
}

func TestPollRespectsBatchSize(t *testing.T) {
	config := testConfig()
	config.BatchSize = 2
	config.Concurrency = 5

	claimer := &fakeClaimer{
		claimFn: func(
			ctx context.Context,
			workerID string,
			limit int,
			leaseDuration time.Duration,
		) ([]domain.Monitor, error) {
			if limit != config.BatchSize {
				t.Errorf("limit = %d, want %d", limit, config.BatchSize)
			}

			return nil, nil
		},
	}

	handler := &fakeHandler{
		handleFn: func(context.Context, domain.Monitor) error {
			return nil
		},
	}

	worker, err := New(config, claimer, handler)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	if err := worker.poll(context.Background()); err != nil {
		t.Fatalf("poll() error = %v", err)
	}
}

func TestPollReturnsClaimError(t *testing.T) {
	expectedErr := errors.New("database unavailable")

	claimer := &fakeClaimer{
		claimFn: func(
			context.Context,
			string,
			int,
			time.Duration,
		) ([]domain.Monitor, error) {
			return nil, expectedErr
		},
	}

	handler := &fakeHandler{
		handleFn: func(context.Context, domain.Monitor) error {
			return nil
		},
	}

	worker, err := New(testConfig(), claimer, handler)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	err = worker.poll(context.Background())

	if !errors.Is(err, expectedErr) {
		t.Fatalf("poll() error = %v, want wrapped %v", err, expectedErr)
	}
}

func TestPollProcessesMonitorsConcurrently(t *testing.T) {
	config := testConfig()
	config.BatchSize = 5
	config.Concurrency = 3

	monitors := []domain.Monitor{
		{ID: "monitor-1"},
		{ID: "monitor-2"},
		{ID: "monitor-3"},
	}

	claimer := &fakeClaimer{
		claimFn: func(
			context.Context,
			string,
			int,
			time.Duration,
		) ([]domain.Monitor, error) {
			return monitors, nil
		},
	}

	started := make(chan struct{}, len(monitors))
	release := make(chan struct{})

	handler := &fakeHandler{
		handleFn: func(ctx context.Context, monitor domain.Monitor) error {
			started <- struct{}{}

			select {
			case <-release:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		},
	}

	worker, err := New(config, claimer, handler)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	done := make(chan error, 1)

	go func() {
		done <- worker.poll(context.Background())
	}()

	// All three monitors should start before any is released.
	for i := 0; i < len(monitors); i++ {
		select {
		case <-started:
		case <-time.After(2 * time.Second):
			close(release)
			t.Fatal("monitors were not processed concurrently")
		}
	}

	close(release)

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("poll() error = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("poll() did not finish")
	}
}

func TestPollRejectsBatchLargerThanLimit(t *testing.T) {
	config := testConfig()
	config.BatchSize = 2
	config.Concurrency = 2

	claimer := &fakeClaimer{
		claimFn: func(
			context.Context,
			string,
			int,
			time.Duration,
		) ([]domain.Monitor, error) {
			// Simulate a broken claimer returning more than requested.
			return []domain.Monitor{
				{ID: "monitor-1"},
				{ID: "monitor-2"},
				{ID: "monitor-3"},
			}, nil
		},
	}

	handler := &fakeHandler{
		handleFn: func(context.Context, domain.Monitor) error {
			t.Fatal("handler must not run for an invalid batch")
			return nil
		},
	}

	worker, err := New(config, claimer, handler)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	err = worker.poll(context.Background())

	if err == nil {
		t.Fatal("poll() expected error for oversized batch")
	}
}

func TestPollReturnsHandlerErrors(t *testing.T) {
	expectedErr := errors.New("probe failed")

	claimer := &fakeClaimer{
		claimFn: func(
			context.Context,
			string,
			int,
			time.Duration,
		) ([]domain.Monitor, error) {
			return []domain.Monitor{
				{ID: "monitor-1"},
				{ID: "monitor-2"},
			}, nil
		},
	}

	handler := &fakeHandler{
		handleFn: func(context.Context, domain.Monitor) error {
			return expectedErr
		},
	}

	worker, err := New(testConfig(), claimer, handler)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	err = worker.poll(context.Background())

	if !errors.Is(err, expectedErr) {
		t.Fatalf("poll() error = %v, want wrapped %v", err, expectedErr)
	}
}

func TestRunPollsImmediately(t *testing.T) {
	config := testConfig()
	config.PollInterval = time.Hour

	claimed := make(chan struct{}, 1)

	claimer := &fakeClaimer{
		claimFn: func(
			context.Context,
			string,
			int,
			time.Duration,
		) ([]domain.Monitor, error) {
			claimed <- struct{}{}
			return nil, nil
		},
	}

	handler := &fakeHandler{
		handleFn: func(context.Context, domain.Monitor) error {
			return nil
		},
	}

	worker, err := New(config, claimer, handler)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan error, 1)

	go func() {
		done <- worker.Run(ctx)
	}()

	select {
	case <-claimed:
		// The first poll happened immediately.
	case <-time.After(2 * time.Second):
		t.Fatal("worker did not poll immediately")
	}

	cancel()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run() error = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("worker did not stop after cancellation")
	}
}

func TestRunStopsWhenContextIsCancelled(t *testing.T) {
	config := testConfig()
	config.PollInterval = time.Hour

	claimer := &fakeClaimer{
		claimFn: func(
			context.Context,
			string,
			int,
			time.Duration,
		) ([]domain.Monitor, error) {
			return nil, nil
		},
	}

	handler := &fakeHandler{
		handleFn: func(context.Context, domain.Monitor) error {
			return nil
		},
	}

	worker, err := New(config, claimer, handler)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())

	done := make(chan error, 1)

	go func() {
		done <- worker.Run(ctx)
	}()

	cancel()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run() error = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("worker did not stop after cancellation")
	}
}

func TestRunReturnsClaimError(t *testing.T) {
	expectedErr := errors.New("database unavailable")

	claimer := &fakeClaimer{
		claimFn: func(
			context.Context,
			string,
			int,
			time.Duration,
		) ([]domain.Monitor, error) {
			return nil, expectedErr
		},
	}

	handler := &fakeHandler{
		handleFn: func(context.Context, domain.Monitor) error {
			return nil
		},
	}

	worker, err := New(testConfig(), claimer, handler)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	err = worker.Run(context.Background())

	if !errors.Is(err, expectedErr) {
		t.Fatalf("Run() error = %v, want wrapped %v", err, expectedErr)
	}
}

func TestPollCompletesMonitorAfterSuccessfulHandle(t *testing.T) {
	completed := false

	claimer := &fakeClaimer{
		claimFn: func(
			context.Context,
			string,
			int,
			time.Duration,
		) ([]domain.Monitor, error) {
			return []domain.Monitor{
				{ID: "monitor-1"},
			}, nil
		},
		completeFn: func(
			ctx context.Context,
			monitorID string,
			workerID string,
		) error {
			if monitorID != "monitor-1" {
				t.Errorf("monitorID = %q, want monitor-1", monitorID)
			}

			if workerID != "test-worker" {
				t.Errorf("workerID = %q, want test-worker", workerID)
			}

			completed = true
			return nil
		},
	}

	handler := &fakeHandler{
		handleFn: func(context.Context, domain.Monitor) error {
			return nil
		},
	}

	worker, err := New(testConfig(), claimer, handler)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	if err := worker.poll(context.Background()); err != nil {
		t.Fatalf("poll() error = %v", err)
	}

	if !completed {
		t.Fatal("expected Complete to be called")
	}
}

func TestPollReleasesMonitorAfterHandlerError(t *testing.T) {
	expectedErr := errors.New("database unavailable")
	released := false

	config := testConfig()

	claimer := &fakeClaimer{
		claimFn: func(
			context.Context,
			string,
			int,
			time.Duration,
		) ([]domain.Monitor, error) {
			return []domain.Monitor{
				{ID: "monitor-1"},
			}, nil
		},
		releaseFn: func(
			ctx context.Context,
			monitorID string,
			workerID string,
			retryAfter time.Duration,
		) error {
			if monitorID != "monitor-1" {
				t.Errorf("monitorID = %q, want monitor-1", monitorID)
			}

			if workerID != config.WorkerID {
				t.Errorf("workerID = %q, want %q", workerID, config.WorkerID)
			}

			if retryAfter != config.PollInterval {
				t.Errorf(
					"retryAfter = %v, want %v",
					retryAfter,
					config.PollInterval,
				)
			}

			released = true
			return nil
		},
	}

	handler := &fakeHandler{
		handleFn: func(context.Context, domain.Monitor) error {
			return expectedErr
		},
	}

	worker, err := New(config, claimer, handler)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	err = worker.poll(context.Background())

	if !errors.Is(err, expectedErr) {
		t.Fatalf("poll() error = %v, want %v", err, expectedErr)
	}

	if !released {
		t.Fatal("expected Release to be called")
	}
}

func TestPollReleasesMonitorAfterContextCancellation(t *testing.T) {
	config := testConfig()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	released := false

	claimer := &fakeClaimer{
		claimFn: func(
			context.Context,
			string,
			int,
			time.Duration,
		) ([]domain.Monitor, error) {
			// Имитируем отмену сразу после получения монитора.
			cancel()

			return []domain.Monitor{
				{ID: "monitor-1"},
			}, nil
		},
		releaseFn: func(
			ctx context.Context,
			monitorID string,
			workerID string,
			retryAfter time.Duration,
		) error {
			if ctx.Err() != nil {
				t.Errorf("Release context is canceled: %v", ctx.Err())
			}

			if monitorID != "monitor-1" {
				t.Errorf("monitorID = %q, want monitor-1", monitorID)
			}

			if workerID != config.WorkerID {
				t.Errorf(
					"workerID = %q, want %q",
					workerID,
					config.WorkerID,
				)
			}

			if _, ok := ctx.Deadline(); !ok {
				t.Error("Release context must have a deadline")
			}

			released = true
			return nil
		},
	}

	handler := &fakeHandler{
		handleFn: func(
			ctx context.Context,
			monitor domain.Monitor,
		) error {
			if ctx.Err() == nil {
				t.Error("handler context should be canceled")
			}

			return ctx.Err()
		},
	}

	worker, err := New(config, claimer, handler)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	err = worker.poll(ctx)

	if err != nil {
		t.Fatalf("poll() error = %v, want nil after cancellation", err)
	}

	if !released {
		t.Fatal("expected Release to be called")
	}
}

func TestPollReturnsCompleteError(t *testing.T) {
	expectedErr := errors.New("complete failed")

	claimer := &fakeClaimer{
		claimFn: func(
			context.Context,
			string,
			int,
			time.Duration,
		) ([]domain.Monitor, error) {
			return []domain.Monitor{{ID: "monitor-1"}}, nil
		},
		completeFn: func(
			context.Context,
			string,
			string,
		) error {
			return expectedErr
		},
	}

	handler := &fakeHandler{
		handleFn: func(context.Context, domain.Monitor) error {
			return nil
		},
	}

	worker, err := New(testConfig(), claimer, handler)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	err = worker.poll(context.Background())

	if !errors.Is(err, expectedErr) {
		t.Fatalf("poll() error = %v, want %v", err, expectedErr)
	}
}

func TestPollReturnsReleaseError(t *testing.T) {
	handlerErr := errors.New("probe failed")
	releaseErr := errors.New("release failed")

	claimer := &fakeClaimer{
		claimFn: func(
			context.Context,
			string,
			int,
			time.Duration,
		) ([]domain.Monitor, error) {
			return []domain.Monitor{{ID: "monitor-1"}}, nil
		},
		releaseFn: func(
			context.Context,
			string,
			string,
			time.Duration,
		) error {
			return releaseErr
		},
	}

	handler := &fakeHandler{
		handleFn: func(context.Context, domain.Monitor) error {
			return handlerErr
		},
	}

	worker, err := New(testConfig(), claimer, handler)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	err = worker.poll(context.Background())

	if !errors.Is(err, handlerErr) {
		t.Errorf("poll() error = %v, want handler error %v", err, handlerErr)
	}

	if !errors.Is(err, releaseErr) {
		t.Errorf("poll() error = %v, want release error %v", err, releaseErr)
	}
}

func TestPollReturnsReleaseErrorAfterContextCancellation(t *testing.T) {
	releaseErr := errors.New("database unavailable during shutdown")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	claimer := &fakeClaimer{
		claimFn: func(
			context.Context,
			string,
			int,
			time.Duration,
		) ([]domain.Monitor, error) {
			cancel()

			return []domain.Monitor{
				{ID: "monitor-1"},
			}, nil
		},
		releaseFn: func(
			context.Context,
			string,
			string,
			time.Duration,
		) error {
			return releaseErr
		},
	}

	handler := &fakeHandler{
		handleFn: func(
			ctx context.Context,
			monitor domain.Monitor,
		) error {
			return ctx.Err()
		},
	}

	worker, err := New(testConfig(), claimer, handler)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	err = worker.poll(ctx)

	if !errors.Is(err, releaseErr) {
		t.Fatalf(
			"poll() error = %v, want release error %v",
			err,
			releaseErr,
		)
	}
}
