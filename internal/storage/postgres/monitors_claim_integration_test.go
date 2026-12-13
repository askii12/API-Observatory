package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/askii12/api-observatory/internal/domain"
)

func createClaimTestMonitor(
	t *testing.T,
	repo *MonitorRepository,
	name string,
	enabled bool,
) domain.Monitor {
	t.Helper()

	monitor := domain.Monitor{
		Name:              name,
		URL:               "https://example.com",
		IntervalSeconds:   60,
		TimeoutMs:         5000,
		FailureThreshold:  domain.DefaultFailureThreshold,
		RecoveryThreshold: domain.DefaultRecoveryThreshold,
		Enabled:           enabled,
	}

	if err := repo.Create(context.Background(), &monitor); err != nil {
		t.Fatalf("create monitor: %v", err)
	}

	return monitor
}

func TestMonitorSchedulerClaimDue(t *testing.T) {
	db, repo := setupIntegrationDB(t)
	sched := newTestScheduler(t, db)
	ctx := context.Background()

	createClaimTestMonitor(t, repo, "Monitor 1", true)
	createClaimTestMonitor(t, repo, "Monitor 2", true)
	createClaimTestMonitor(t, repo, "Monitor 3", true)

	firstBatch, err := sched.ClaimDue(
		ctx,
		"worker-1",
		2,
		time.Minute,
	)
	if err != nil {
		t.Fatalf("first claim: %v", err)
	}

	if len(firstBatch) != 2 {
		t.Fatalf("expected 2 claimed monitors, got %d", len(firstBatch))
	}

	secondBatch, err := sched.ClaimDue(
		ctx,
		"worker-2",
		2,
		time.Minute,
	)
	if err != nil {
		t.Fatalf("second claim: %v", err)
	}

	if len(secondBatch) != 1 {
		t.Fatalf("expected 1 remaining monitor, got %d", len(secondBatch))
	}

	thirdBatch, err := sched.ClaimDue(
		ctx,
		"worker-3",
		2,
		time.Minute,
	)
	if err != nil {
		t.Fatalf("third claim: %v", err)
	}

	if len(thirdBatch) != 0 {
		t.Fatalf("expected 0 monitors, got %d", len(thirdBatch))
	}

	// Verify that all claimed monitors have an active lease.
	var leasedCount int

	err = db.QueryRowContext(
		ctx,
		`SELECT COUNT(*) FROM monitor_locations
		 WHERE lease_owner IS NOT NULL
		   AND lease_expires_at > NOW()`,
	).Scan(&leasedCount)
	if err != nil {
		t.Fatalf("count leased monitors: %v", err)
	}

	if leasedCount != 3 {
		t.Errorf("expected 3 leased monitors, got %d", leasedCount)
	}
}

func TestMonitorSchedulerClaimDueReclaimsExpiredLease(t *testing.T) {
	db, repo := setupIntegrationDB(t)
	sched := newTestScheduler(t, db)
	ctx := context.Background()

	monitor := createClaimTestMonitor(t, repo, "Expiring monitor", true)

	firstBatch, err := sched.ClaimDue(
		ctx,
		"worker-1",
		1,
		time.Hour,
	)
	if err != nil {
		t.Fatalf("first claim: %v", err)
	}

	if len(firstBatch) != 1 {
		t.Fatalf("expected 1 claimed monitor, got %d", len(firstBatch))
	}

	// Simulate an expired lease without waiting.
	_, err = db.ExecContext(
		ctx,
		`UPDATE monitor_locations
		 SET lease_expires_at = NOW() - INTERVAL '1 second'
		 WHERE monitor_id = $1`,
		monitor.ID,
	)
	if err != nil {
		t.Fatalf("expire lease: %v", err)
	}

	secondBatch, err := sched.ClaimDue(
		ctx,
		"worker-2",
		1,
		time.Minute,
	)
	if err != nil {
		t.Fatalf("second claim: %v", err)
	}

	if len(secondBatch) != 1 {
		t.Fatalf("expected expired lease to be reclaimed, got %d monitors", len(secondBatch))
	}

	if secondBatch[0].ID != monitor.ID {
		t.Errorf(
			"expected monitor %s to be reclaimed, got %s",
			monitor.ID,
			secondBatch[0].ID,
		)
	}
}

func TestMonitorSchedulerClaimDueSkipsDisabledAndFutureMonitors(t *testing.T) {
	db, repo := setupIntegrationDB(t)
	sched := newTestScheduler(t, db)
	ctx := context.Background()

	createClaimTestMonitor(t, repo, "Disabled monitor", false)

	futureMonitor := createClaimTestMonitor(
		t,
		repo,
		"Future monitor",
		true,
	)

	_, err := db.ExecContext(
		ctx,
		`INSERT INTO monitor_locations (monitor_id, location, next_run_at)
		 VALUES ($1, 'default', NOW() + INTERVAL '1 hour')`,
		futureMonitor.ID,
	)
	if err != nil {
		t.Fatalf("schedule future monitor: %v", err)
	}

	claimed, err := sched.ClaimDue(
		ctx,
		"worker-1",
		10,
		time.Minute,
	)
	if err != nil {
		t.Fatalf("claim due monitors: %v", err)
	}

	if len(claimed) != 0 {
		t.Fatalf("expected no monitors to be claimed, got %d", len(claimed))
	}
}

func TestMonitorSchedulerClaimDueRejectsInvalidArguments(t *testing.T) {
	db, _ := setupIntegrationDB(t)
	sched := newTestScheduler(t, db)
	ctx := context.Background()

	tests := []struct {
		name          string
		workerID      string
		limit         int
		leaseDuration time.Duration
	}{
		{
			name:          "empty worker ID",
			workerID:      "",
			limit:         1,
			leaseDuration: time.Minute,
		},
		{
			name:          "whitespace worker ID",
			workerID:      "   ",
			limit:         1,
			leaseDuration: time.Minute,
		},
		{
			name:          "zero limit",
			workerID:      "worker-1",
			limit:         0,
			leaseDuration: time.Minute,
		},
		{
			name:          "negative limit",
			workerID:      "worker-1",
			limit:         -1,
			leaseDuration: time.Minute,
		},
		{
			name:          "zero lease duration",
			workerID:      "worker-1",
			limit:         1,
			leaseDuration: 0,
		},
		{
			name:          "negative lease duration",
			workerID:      "worker-1",
			limit:         1,
			leaseDuration: -time.Second,
		},
		{
			name:          "sub-microsecond lease duration",
			workerID:      "worker-1",
			limit:         1,
			leaseDuration: time.Nanosecond,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := sched.ClaimDue(
				ctx,
				tt.workerID,
				tt.limit,
				tt.leaseDuration,
			)

			if err == nil {
				t.Fatal("expected validation error, got nil")
			}
		})
	}
}
func TestMonitorSchedulerComplete(t *testing.T) {
	db, repo := setupIntegrationDB(t)
	sched := newTestScheduler(t, db)
	ctx := context.Background()

	monitor := createClaimTestMonitor(t, repo, "Complete monitor", true)

	claimed, err := sched.ClaimDue(ctx, "worker-1", 1, time.Minute)
	if err != nil {
		t.Fatalf("claim monitor: %v", err)
	}
	if len(claimed) != 1 {
		t.Fatalf("expected 1 claimed monitor, got %d", len(claimed))
	}

	if err := sched.Complete(ctx, monitor.ID, "worker-1"); err != nil {
		t.Fatalf("complete monitor: %v", err)
	}

	var nextRunIsFuture bool
	var leaseOwnerIsNull bool
	var leaseExpiryIsNull bool

	err = db.QueryRowContext(
		ctx,
		`SELECT
            next_run_at > NOW() + INTERVAL '55 seconds',
            lease_owner IS NULL,
            lease_expires_at IS NULL
         FROM monitor_locations
         WHERE monitor_id = $1`,
		monitor.ID,
	).Scan(
		&nextRunIsFuture,
		&leaseOwnerIsNull,
		&leaseExpiryIsNull,
	)
	if err != nil {
		t.Fatalf("query completed monitor: %v", err)
	}

	if !nextRunIsFuture {
		t.Error("expected next_run_at to be scheduled approximately 60 seconds ahead")
	}
	if !leaseOwnerIsNull {
		t.Error("expected lease_owner to be NULL")
	}
	if !leaseExpiryIsNull {
		t.Error("expected lease_expires_at to be NULL")
	}
}
func TestMonitorSchedulerRelease(t *testing.T) {
	db, repo := setupIntegrationDB(t)
	sched := newTestScheduler(t, db)
	ctx := context.Background()

	monitor := createClaimTestMonitor(t, repo, "Release monitor", true)

	claimed, err := sched.ClaimDue(ctx, "worker-1", 1, time.Minute)
	if err != nil {
		t.Fatalf("claim monitor: %v", err)
	}
	if len(claimed) != 1 {
		t.Fatalf("expected 1 claimed monitor, got %d", len(claimed))
	}

	retryAfter := 2 * time.Minute

	if err := sched.Release(ctx, monitor.ID, "worker-1", retryAfter); err != nil {
		t.Fatalf("release monitor: %v", err)
	}

	var retryIsScheduled bool
	var leaseOwnerIsNull bool
	var leaseExpiryIsNull bool

	err = db.QueryRowContext(
		ctx,
		`SELECT
            next_run_at > NOW() + INTERVAL '110 seconds',
            lease_owner IS NULL,
            lease_expires_at IS NULL
         FROM monitor_locations
         WHERE monitor_id = $1`,
		monitor.ID,
	).Scan(
		&retryIsScheduled,
		&leaseOwnerIsNull,
		&leaseExpiryIsNull,
	)
	if err != nil {
		t.Fatalf("query released monitor: %v", err)
	}

	if !retryIsScheduled {
		t.Error("expected retry to be scheduled approximately 2 minutes ahead")
	}
	if !leaseOwnerIsNull {
		t.Error("expected lease_owner to be NULL")
	}
	if !leaseExpiryIsNull {
		t.Error("expected lease_expires_at to be NULL")
	}

	// The monitor must not be claimable before its retry time.
	nextBatch, err := sched.ClaimDue(ctx, "worker-2", 1, time.Minute)
	if err != nil {
		t.Fatalf("claim released monitor: %v", err)
	}
	if len(nextBatch) != 0 {
		t.Errorf("expected no monitor to be claimable yet, got %d", len(nextBatch))
	}
}
func TestMonitorSchedulerCompleteRejectsWrongWorker(t *testing.T) {
	db, repo := setupIntegrationDB(t)
	sched := newTestScheduler(t, db)
	ctx := context.Background()

	monitor := createClaimTestMonitor(t, repo, "Ownership monitor", true)

	_, err := sched.ClaimDue(ctx, "worker-1", 1, time.Minute)
	if err != nil {
		t.Fatalf("claim monitor: %v", err)
	}

	err = sched.Complete(ctx, monitor.ID, "worker-2")
	if !errors.Is(err, domain.ErrLeaseLost) {
		t.Fatalf("Complete() error = %v, want %v", err, domain.ErrLeaseLost)
	}
}

func TestMonitorSchedulerReleaseRejectsWrongWorker(t *testing.T) {
	db, repo := setupIntegrationDB(t)
	sched := newTestScheduler(t, db)
	ctx := context.Background()

	monitor := createClaimTestMonitor(t, repo, "Ownership monitor", true)

	_, err := sched.ClaimDue(ctx, "worker-1", 1, time.Minute)
	if err != nil {
		t.Fatalf("claim monitor: %v", err)
	}

	err = sched.Release(ctx, monitor.ID, "worker-2", time.Minute)
	if !errors.Is(err, domain.ErrLeaseLost) {
		t.Fatalf("Release() error = %v, want %v", err, domain.ErrLeaseLost)
	}
}
func TestMonitorSchedulerCompleteRejectsExpiredLease(t *testing.T) {
	db, repo := setupIntegrationDB(t)
	sched := newTestScheduler(t, db)
	ctx := context.Background()

	monitor := createClaimTestMonitor(t, repo, "Expired lease monitor", true)

	_, err := sched.ClaimDue(ctx, "worker-1", 1, time.Minute)
	if err != nil {
		t.Fatalf("claim monitor: %v", err)
	}

	_, err = db.ExecContext(
		ctx,
		`UPDATE monitor_locations
         SET lease_expires_at = NOW() - INTERVAL '1 second'
         WHERE monitor_id = $1`,
		monitor.ID,
	)
	if err != nil {
		t.Fatalf("expire lease: %v", err)
	}

	err = sched.Complete(ctx, monitor.ID, "worker-1")
	if !errors.Is(err, domain.ErrLeaseLost) {
		t.Fatalf("Complete() error = %v, want %v", err, domain.ErrLeaseLost)
	}
}

func TestMonitorSchedulerReleaseRejectsExpiredLease(t *testing.T) {
	db, repo := setupIntegrationDB(t)
	sched := newTestScheduler(t, db)
	ctx := context.Background()

	monitor := createClaimTestMonitor(t, repo, "Expired lease monitor", true)

	_, err := sched.ClaimDue(ctx, "worker-1", 1, time.Minute)
	if err != nil {
		t.Fatalf("claim monitor: %v", err)
	}

	_, err = db.ExecContext(
		ctx,
		`UPDATE monitor_locations
         SET lease_expires_at = NOW() - INTERVAL '1 second'
         WHERE monitor_id = $1`,
		monitor.ID,
	)
	if err != nil {
		t.Fatalf("expire lease: %v", err)
	}

	err = sched.Release(ctx, monitor.ID, "worker-1", time.Minute)
	if !errors.Is(err, domain.ErrLeaseLost) {
		t.Fatalf("Release() error = %v, want %v", err, domain.ErrLeaseLost)
	}
}

// Several workers claiming at the same moment must never receive the same
// monitor: FOR UPDATE SKIP LOCKED plus the lease make claims exclusive.
func TestMonitorSchedulerClaimDueConcurrentWorkersNeverShareMonitor(t *testing.T) {
	db, repo := setupIntegrationDB(t)
	sched := newTestScheduler(t, db)
	ctx := context.Background()

	const (
		monitorCount = 30
		workerCount  = 6
		batchSize    = 4
	)

	for i := range monitorCount {
		createClaimTestMonitor(t, repo, fmt.Sprintf("Concurrent monitor %d", i), true)
	}

	start := make(chan struct{})
	claimed := make([][]string, workerCount)
	errs := make(chan error, workerCount)

	var wg sync.WaitGroup
	for w := range workerCount {
		wg.Go(func() {
			<-start

			workerID := fmt.Sprintf("worker-%d", w)
			for {
				batch, err := sched.ClaimDue(ctx, workerID, batchSize, time.Minute)
				if err != nil {
					errs <- fmt.Errorf("%s: %w", workerID, err)
					return
				}
				if len(batch) == 0 {
					return
				}
				for _, monitor := range batch {
					claimed[w] = append(claimed[w], monitor.ID)
				}
			}
		})
	}

	close(start)
	wg.Wait()
	close(errs)

	for err := range errs {
		t.Fatalf("claim failed: %v", err)
	}

	owners := map[string]int{}
	for w, ids := range claimed {
		for _, id := range ids {
			if previous, seen := owners[id]; seen {
				t.Errorf("monitor %s claimed by worker-%d and worker-%d", id, previous, w)
			}
			owners[id] = w
		}
	}

	if len(owners) != monitorCount {
		t.Errorf("claimed %d distinct monitors, want %d", len(owners), monitorCount)
	}
}

func newTestScheduler(t *testing.T, db *sql.DB) *MonitorScheduler {
	t.Helper()
	scheduler, err := NewMonitorScheduler(db, domain.DefaultLocation)
	if err != nil {
		t.Fatal(err)
	}
	return scheduler
}
