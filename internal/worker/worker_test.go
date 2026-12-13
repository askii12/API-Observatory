package worker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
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
		Location:        domain.DefaultLocation,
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
		worker, err := New(testConfig(), claimer, handler, nil, nil)

		if err != nil {
			t.Fatalf("New() error = %v", err)
		}

		if worker == nil {
			t.Fatal("New() returned nil worker")
		}
	})

	t.Run("rejects nil claimer", func(t *testing.T) {
		_, err := New(testConfig(), nil, handler, nil, nil)

		if err == nil {
			t.Fatal("New() expected error for nil claimer")
		}
	})

	t.Run("rejects nil handler", func(t *testing.T) {
		_, err := New(testConfig(), claimer, nil, nil, nil)

		if err == nil {
			t.Fatal("New() expected error for nil handler")
		}
	})

	t.Run("rejects invalid config", func(t *testing.T) {
		config := testConfig()
		config.Concurrency = 0

		_, err := New(config, claimer, handler, nil, nil)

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

	worker, err := New(config, claimer, handler, nil, nil)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	if err := worker.poll(context.Background(), context.Background()); err != nil {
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

	worker, err := New(config, claimer, handler, nil, nil)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	if err := worker.poll(context.Background(), context.Background()); err != nil {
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

	worker, err := New(testConfig(), claimer, handler, nil, nil)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	err = worker.poll(context.Background(), context.Background())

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

	worker, err := New(config, claimer, handler, nil, nil)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	done := make(chan error, 1)

	go func() {
		done <- worker.poll(context.Background(), context.Background())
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

	worker, err := New(config, claimer, handler, nil, nil)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	err = worker.poll(context.Background(), context.Background())

	if err == nil {
		t.Fatal("poll() expected error for oversized batch")
	}
}

func TestPollIsolatesMonitorFailures(t *testing.T) {
	var mu sync.Mutex
	completed := map[string]bool{}
	released := map[string]bool{}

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
		completeFn: func(_ context.Context, monitorID, _ string) error {
			mu.Lock()
			defer mu.Unlock()
			completed[monitorID] = true
			return nil
		},
		releaseFn: func(
			_ context.Context,
			monitorID string,
			_ string,
			_ time.Duration,
		) error {
			mu.Lock()
			defer mu.Unlock()
			released[monitorID] = true
			return nil
		},
	}

	handler := &fakeHandler{
		handleFn: func(_ context.Context, monitor domain.Monitor) error {
			if monitor.ID == "monitor-1" {
				return errors.New("probe failed")
			}
			return nil
		},
	}

	logger, logs := newTestLogger()

	worker, err := New(testConfig(), claimer, handler, logger, nil)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	if err := worker.poll(context.Background(), context.Background()); err != nil {
		t.Fatalf("poll() error = %v, want nil: monitor failures must not fail the poll", err)
	}

	if !released["monitor-1"] || completed["monitor-1"] {
		t.Error("failed monitor-1 must be released, not completed")
	}

	if !completed["monitor-2"] || released["monitor-2"] {
		t.Error("successful monitor-2 must be completed, not released")
	}

	records := logs()
	if len(records) != 1 {
		t.Fatalf("got %d log records, want 1: %v", len(records), records)
	}

	record := records[0]
	if record["level"] != "ERROR" {
		t.Errorf("level = %v, want ERROR", record["level"])
	}
	if record["monitor_id"] != "monitor-1" {
		t.Errorf("monitor_id = %v, want monitor-1", record["monitor_id"])
	}
	if record["worker_id"] != "test-worker" {
		t.Errorf("worker_id = %v, want test-worker", record["worker_id"])
	}
}

func TestPollLogsLostLeaseAsWarning(t *testing.T) {
	claimer := &fakeClaimer{
		claimFn: func(
			context.Context,
			string,
			int,
			time.Duration,
		) ([]domain.Monitor, error) {
			return []domain.Monitor{{ID: "monitor-1"}}, nil
		},
		completeFn: func(context.Context, string, string) error {
			return fmt.Errorf("monitor monitor-1: %w", domain.ErrLeaseLost)
		},
	}

	handler := &fakeHandler{
		handleFn: func(context.Context, domain.Monitor) error {
			return nil
		},
	}

	logger, logs := newTestLogger()

	worker, err := New(testConfig(), claimer, handler, logger, nil)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	if err := worker.poll(context.Background(), context.Background()); err != nil {
		t.Fatalf("poll() error = %v, want nil", err)
	}

	records := logs()
	if len(records) != 1 {
		t.Fatalf("got %d log records, want 1: %v", len(records), records)
	}

	if records[0]["level"] != "WARN" {
		t.Errorf("level = %v, want WARN", records[0]["level"])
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

	worker, err := New(config, claimer, handler, nil, nil)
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

	worker, err := New(config, claimer, handler, nil, nil)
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

func TestRunContinuesAfterClaimError(t *testing.T) {
	config := testConfig()
	config.PollInterval = 10 * time.Millisecond

	// The first claim fails (e.g. PostgreSQL restarting), the next ones succeed.
	var calls atomic.Int32
	recovered := make(chan struct{})

	claimer := &fakeClaimer{
		claimFn: func(
			context.Context,
			string,
			int,
			time.Duration,
		) ([]domain.Monitor, error) {
			switch calls.Add(1) {
			case 1:
				return nil, errors.New("database unavailable")
			case 2:
				close(recovered)
			}
			return nil, nil
		},
	}

	handler := &fakeHandler{
		handleFn: func(context.Context, domain.Monitor) error {
			return nil
		},
	}

	logger, logs := newTestLogger()

	worker, err := New(config, claimer, handler, logger, nil)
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
	case <-recovered:
	case err := <-done:
		t.Fatalf("Run() exited after a claim error: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("worker did not poll again after a claim error")
	}

	cancel()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run() error = %v, want nil", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("worker did not stop after cancellation")
	}

	if errorRecords := withLevel(logs(), "ERROR"); len(errorRecords) != 1 {
		t.Fatalf("want exactly one ERROR record for the failed poll, got %v", errorRecords)
	}
}

func TestRunDrainsInFlightProbeOnShutdown(t *testing.T) {
	config := testConfig()
	config.PollInterval = time.Hour
	config.ShutdownTimeout = testWait

	var claims atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})
	completed := make(chan struct{})

	claimer := &fakeClaimer{
		claimFn: func(
			context.Context,
			string,
			int,
			time.Duration,
		) ([]domain.Monitor, error) {
			if claims.Add(1) > 1 {
				return nil, nil
			}
			return []domain.Monitor{{ID: "monitor-1"}}, nil
		},
		completeFn: func(context.Context, string, string) error {
			close(completed)
			return nil
		},
		releaseFn: func(context.Context, string, string, time.Duration) error {
			t.Error("Release called: the probe should have been allowed to finish")
			return nil
		},
	}

	handler := &fakeHandler{
		handleFn: func(ctx context.Context, _ domain.Monitor) error {
			close(started)
			<-release

			// The probe must still be able to save its result.
			return ctx.Err()
		},
	}

	worker, err := New(config, claimer, handler, nil, nil)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan error, 1)
	go func() {
		done <- worker.Run(ctx)
	}()

	<-started
	cancel()

	// Shutdown has started, but the in-flight probe is still running.
	select {
	case err := <-done:
		t.Fatalf("Run() returned %v before the in-flight probe finished", err)
	case <-time.After(100 * time.Millisecond):
	}

	close(release)

	select {
	case <-completed:
	case <-time.After(testWait):
		t.Fatal("monitor was not completed after the probe finished")
	}

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run() error = %v, want nil", err)
		}
	case <-time.After(testWait):
		t.Fatal("Run() did not return after draining")
	}

	if got := claims.Load(); got != 1 {
		t.Errorf("ClaimDue called %d times, want 1: no claims after shutdown", got)
	}
}

func TestRunCancelsProbesAfterShutdownTimeout(t *testing.T) {
	config := testConfig()
	config.PollInterval = time.Hour
	config.ShutdownTimeout = 50 * time.Millisecond

	started := make(chan struct{})
	released := make(chan struct{})

	claimer := &fakeClaimer{
		claimFn: func(
			context.Context,
			string,
			int,
			time.Duration,
		) ([]domain.Monitor, error) {
			return []domain.Monitor{{ID: "monitor-1"}}, nil
		},
		releaseFn: func(ctx context.Context, _ string, _ string, _ time.Duration) error {
			if ctx.Err() != nil {
				t.Errorf("Release context is cancelled: %v", ctx.Err())
			}
			close(released)
			return nil
		},
	}

	handler := &fakeHandler{
		handleFn: func(ctx context.Context, _ domain.Monitor) error {
			close(started)
			<-ctx.Done() // A probe that would hang without cancellation.
			return ctx.Err()
		},
	}

	logger, logs := newTestLogger()

	worker, err := New(config, claimer, handler, logger, nil)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan error, 1)
	go func() {
		done <- worker.Run(ctx)
	}()

	<-started
	cancel()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run() error = %v, want nil", err)
		}
	case <-time.After(testWait):
		t.Fatal("Run() did not return after the shutdown timeout")
	}

	select {
	case <-released:
	default:
		t.Fatal("lease of the cancelled probe was not released")
	}

	if warnings := withLevel(logs(), "WARN"); len(warnings) != 1 {
		t.Errorf("want one WARN record about the shutdown timeout, got %v", warnings)
	}

	// The probe cancelled by shutdown is not an error of the monitor.
	if errorRecords := withLevel(logs(), "ERROR"); len(errorRecords) != 0 {
		t.Errorf("want no ERROR records, got %v", errorRecords)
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

	worker, err := New(testConfig(), claimer, handler, nil, nil)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	if err := worker.poll(context.Background(), context.Background()); err != nil {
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

	worker, err := New(config, claimer, handler, nil, nil)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	err = worker.processMonitor(context.Background(), domain.Monitor{ID: "monitor-1"})

	if !errors.Is(err, expectedErr) {
		t.Fatalf("processMonitor() error = %v, want %v", err, expectedErr)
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

	worker, err := New(config, claimer, handler, nil, nil)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	err = worker.poll(ctx, ctx)

	if err != nil {
		t.Fatalf("poll() error = %v, want nil after cancellation", err)
	}

	if !released {
		t.Fatal("expected Release to be called")
	}
}

func TestProcessMonitorReturnsCompleteError(t *testing.T) {
	expectedErr := errors.New("complete failed")

	claimer := &fakeClaimer{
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

	worker, err := New(testConfig(), claimer, handler, nil, nil)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	err = worker.processMonitor(context.Background(), domain.Monitor{ID: "monitor-1"})

	if !errors.Is(err, expectedErr) {
		t.Fatalf("processMonitor() error = %v, want %v", err, expectedErr)
	}
}

func TestProcessMonitorReturnsReleaseError(t *testing.T) {
	handlerErr := errors.New("probe failed")
	releaseErr := errors.New("release failed")

	claimer := &fakeClaimer{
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

	worker, err := New(testConfig(), claimer, handler, nil, nil)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	err = worker.processMonitor(context.Background(), domain.Monitor{ID: "monitor-1"})

	if !errors.Is(err, handlerErr) {
		t.Errorf("processMonitor() error = %v, want handler error %v", err, handlerErr)
	}

	if !errors.Is(err, releaseErr) {
		t.Errorf("processMonitor() error = %v, want release error %v", err, releaseErr)
	}
}

func TestProcessMonitorReturnsReleaseErrorAfterContextCancellation(t *testing.T) {
	releaseErr := errors.New("database unavailable during shutdown")

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	claimer := &fakeClaimer{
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

	worker, err := New(testConfig(), claimer, handler, nil, nil)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	err = worker.processMonitor(ctx, domain.Monitor{ID: "monitor-1"})

	if !errors.Is(err, releaseErr) {
		t.Fatalf(
			"processMonitor() error = %v, want release error %v",
			err,
			releaseErr,
		)
	}

	// The expected shutdown cancellation must not be reported as a failure.
	if errors.Is(err, context.Canceled) {
		t.Errorf("processMonitor() error = %v, must not include context.Canceled", err)
	}
}

// syncBuffer is a goroutine-safe io.Writer: worker goroutines log concurrently.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// newTestLogger returns a JSON logger and a function that decodes everything
// logged so far into one map per record.
func newTestLogger() (*slog.Logger, func() []map[string]any) {
	buf := &syncBuffer{}
	logger := slog.New(slog.NewJSONHandler(buf, nil))

	return logger, func() []map[string]any {
		var records []map[string]any

		for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
			if line == "" {
				continue
			}

			var record map[string]any
			if err := json.Unmarshal([]byte(line), &record); err != nil {
				panic(fmt.Sprintf("decode log record %q: %v", line, err))
			}

			records = append(records, record)
		}

		return records
	}
}

const testWait = 2 * time.Second

// withLevel returns the log records with the given level ("INFO", "WARN"...).
func withLevel(records []map[string]any, level string) []map[string]any {
	var matched []map[string]any

	for _, record := range records {
		if record["level"] == level {
			matched = append(matched, record)
		}
	}

	return matched
}

// A monitor deleted while being probed is a normal event: the result is
// dropped without an error and without a pointless Release of a gone row.
func TestProcessMonitorDiscardsResultOfDeletedMonitor(t *testing.T) {
	var releaseCalls int

	claimer := &fakeClaimer{
		releaseFn: func(context.Context, string, string, time.Duration) error {
			releaseCalls++
			return domain.ErrLeaseLost
		},
	}

	handler := &fakeHandler{
		handleFn: func(context.Context, domain.Monitor) error {
			return fmt.Errorf("save probe result: %w", domain.ErrNotFound)
		},
	}

	logger, records := newTestLogger()

	worker, err := New(testConfig(), claimer, handler, logger, nil)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	err = worker.processMonitor(context.Background(), domain.Monitor{ID: "monitor-1"})
	if err != nil {
		t.Fatalf("processMonitor() error = %v, want nil", err)
	}

	if releaseCalls != 0 {
		t.Errorf("Release called %d times, want 0", releaseCalls)
	}

	info := withLevel(records(), "INFO")
	if len(info) != 1 || info[0]["monitor_id"] != "monitor-1" {
		t.Errorf("INFO records = %v, want one for monitor-1", info)
	}
}
