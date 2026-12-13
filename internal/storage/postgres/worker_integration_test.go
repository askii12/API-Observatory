package postgres

// End-to-end tests of the worker against real PostgreSQL. They live in this
// package rather than in internal/worker because `go test ./...` runs packages
// in parallel, and every integration test truncates the same test database:
// keeping them in one package keeps them sequential.

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/askii12/api-observatory/internal/domain"
	"github.com/askii12/api-observatory/internal/worker"
)

const e2eWait = 5 * time.Second

// fakeEngine stands in for the HTTP probe: the real one refuses local
// targets (SSRF protection), so it cannot reach an httptest server.
type fakeEngine struct {
	checkFn func(ctx context.Context, monitor domain.Monitor) domain.ProbeResult
}

func (f fakeEngine) Check(ctx context.Context, monitor domain.Monitor) domain.ProbeResult {
	return f.checkFn(ctx, monitor)
}

func successResult(monitor domain.Monitor) domain.ProbeResult {
	statusCode := 200
	return domain.ProbeResult{
		MonitorID:  monitor.ID,
		Status:     domain.ProbeStatusSuccess,
		StatusCode: &statusCode,
		LatencyMs:  42,
		CheckedAt:  time.Now().UTC(),
	}
}

// lockedBuffer is a goroutine-safe log sink: probes log concurrently.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) records(t *testing.T) []map[string]any {
	t.Helper()

	b.mu.Lock()
	defer b.mu.Unlock()

	var records []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(b.buf.String()), "\n") {
		if line == "" {
			continue
		}
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("decode log record %q: %v", line, err)
		}
		records = append(records, record)
	}

	return records
}

// startWorker runs a worker with real repositories and the given engine.
// It returns a function that stops the worker and waits for Run to return.
func startWorker(
	t *testing.T,
	db *sql.DB,
	results *ProbeResultRepository,
	engine fakeEngine,
	logs *lockedBuffer,
) (done <-chan error, stop func() error) {
	t.Helper()

	handler, err := worker.NewProbeHandler(engine, results, domain.DefaultLocation, nil)
	if err != nil {
		t.Fatalf("NewProbeHandler() error = %v", err)
	}

	w, err := worker.New(
		worker.Config{
			WorkerID:        "e2e-worker",
			Location:        domain.DefaultLocation,
			PollInterval:    50 * time.Millisecond,
			BatchSize:       10,
			Concurrency:     5,
			LeaseDuration:   time.Minute,
			ShutdownTimeout: 5 * time.Second,
		},
		newTestScheduler(t, db),
		handler,
		slog.New(slog.NewJSONHandler(logs, nil)),
		nil,
	)
	if err != nil {
		t.Fatalf("worker.New() error = %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	runDone := make(chan error, 1)

	go func() {
		runDone <- w.Run(ctx)
	}()

	stopped := false
	stop = func() error {
		if stopped {
			return nil
		}
		stopped = true
		cancel()

		select {
		case err := <-runDone:
			return err
		case <-time.After(e2eWait):
			t.Fatal("worker did not stop")
			return nil
		}
	}
	t.Cleanup(func() { _ = stop() })

	return runDone, stop
}

func countResults(t *testing.T, results *ProbeResultRepository, monitorID string) int {
	t.Helper()

	list, err := results.ListByMonitorID(context.Background(), monitorID, 100, 0)
	if err != nil {
		t.Fatalf("list probe results: %v", err)
	}
	return len(list)
}

func waitUntil(t *testing.T, what string, condition func() bool) {
	t.Helper()

	deadline := time.Now().Add(e2eWait)
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting until %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestWorkerProbesDueMonitorEndToEnd(t *testing.T) {
	db, repo := setupIntegrationDB(t)
	results := NewProbeResultRepository(db)
	logs := &lockedBuffer{}

	monitor := createClaimTestMonitor(t, repo, "E2E monitor", true)

	var mu sync.Mutex
	checks := 0
	engine := fakeEngine{checkFn: func(_ context.Context, m domain.Monitor) domain.ProbeResult {
		mu.Lock()
		checks++
		mu.Unlock()
		return successResult(m)
	}}

	_, stop := startWorker(t, db, results, engine, logs)

	waitUntil(t, "the probe result is saved", func() bool {
		return countResults(t, results, monitor.ID) == 1
	})

	// Let a few more polls run: the monitor must not be probed again.
	time.Sleep(200 * time.Millisecond)

	if err := stop(); err != nil {
		t.Fatalf("Run() error = %v", err)
	}

	mu.Lock()
	if checks != 1 {
		t.Errorf("monitor probed %d times, want 1", checks)
	}
	mu.Unlock()

	var (
		leaseOwner   *string
		secondsAhead float64
	)
	err := db.QueryRowContext(
		context.Background(),
		`SELECT lease_owner, EXTRACT(EPOCH FROM next_run_at - NOW())
		 FROM monitor_locations WHERE monitor_id = $1`,
		monitor.ID,
	).Scan(&leaseOwner, &secondsAhead)
	if err != nil {
		t.Fatalf("read monitor: %v", err)
	}

	if leaseOwner != nil {
		t.Errorf("lease_owner = %q, want NULL after Complete", *leaseOwner)
	}

	// Complete schedules the next run one interval (60s) ahead.
	if secondsAhead < 50 || secondsAhead > 61 {
		t.Errorf("next run in %.1fs, want about 60s", secondsAhead)
	}

	saved, err := results.ListByMonitorID(context.Background(), monitor.ID, 1, 0)
	if err != nil {
		t.Fatalf("list probe results: %v", err)
	}
	if saved[0].Status != domain.ProbeStatusSuccess || *saved[0].StatusCode != 200 {
		t.Errorf("saved result = %+v, want success with status 200", saved[0])
	}

	if errorRecords := withLevel(logs.records(t), "ERROR"); len(errorRecords) != 0 {
		t.Errorf("unexpected ERROR records: %v", errorRecords)
	}
}

// Regression test for the worker crash found in review: deleting a monitor
// while it is being probed made the result insert fail (foreign key) and the
// lease release find no row, and the worker process exited. Now the result is
// discarded and logged at info level: deleting a monitor is a normal event.
func TestWorkerSurvivesMonitorDeletedDuringProbe(t *testing.T) {
	db, repo := setupIntegrationDB(t)
	results := NewProbeResultRepository(db)
	logs := &lockedBuffer{}

	deleted := createClaimTestMonitor(t, repo, "Deleted during probe", true)
	kept := createClaimTestMonitor(t, repo, "Kept", true)

	engine := fakeEngine{checkFn: func(ctx context.Context, m domain.Monitor) domain.ProbeResult {
		if m.ID == deleted.ID {
			// A user deletes the monitor while its probe is running.
			if err := repo.Delete(ctx, m.ID); err != nil {
				t.Errorf("delete monitor during probe: %v", err)
			}
		}
		return successResult(m)
	}}

	done, stop := startWorker(t, db, results, engine, logs)

	waitUntil(t, "the other monitor's result is saved", func() bool {
		return countResults(t, results, kept.ID) == 1
	})

	// The worker must keep running after the failed monitor.
	select {
	case err := <-done:
		t.Fatalf("worker exited after the monitor was deleted: %v", err)
	case <-time.After(200 * time.Millisecond):
	}

	if err := stop(); err != nil {
		t.Fatalf("Run() error = %v", err)
	}

	if got := countResults(t, results, deleted.ID); got != 0 {
		t.Errorf("deleted monitor has %d results, want 0", got)
	}

	records := logs.records(t)

	info := withLevel(records, "INFO")
	var discarded int
	for _, record := range info {
		if record["msg"] == "monitor deleted during probe, result discarded" && record["monitor_id"] == deleted.ID {
			discarded++
		}
	}
	if discarded != 1 {
		t.Errorf("want one \"result discarded\" INFO record for the deleted monitor, got %v", info)
	}

	if warnings := withLevel(records, "WARN"); len(warnings) != 0 {
		t.Errorf("unexpected WARN records: %v", warnings)
	}

	if errorRecords := withLevel(records, "ERROR"); len(errorRecords) != 0 {
		t.Errorf("unexpected ERROR records: %v", errorRecords)
	}
}

func withLevel(records []map[string]any, level string) []map[string]any {
	var matched []map[string]any
	for _, record := range records {
		if record["level"] == level {
			matched = append(matched, record)
		}
	}
	return matched
}
