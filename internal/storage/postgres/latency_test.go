package postgres

import (
	"context"
	"testing"
	"time"

	"github.com/askii12/api-observatory/internal/domain"
)

func TestAnalyticsRepositoryLatencyTimeline(t *testing.T) {
	db, monitorRepo := setupIntegrationDB(t)
	repo := NewAnalyticsRepository(db)

	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Minute)

	monitor := &domain.Monitor{
		Name:              "Latency Timeline Test",
		URL:               "https://example.com",
		IntervalSeconds:   60,
		TimeoutMs:         5000,
		FailureThreshold:  domain.DefaultFailureThreshold,
		RecoveryThreshold: domain.DefaultRecoveryThreshold,
		Enabled:           true,
	}

	if err := monitorRepo.Create(ctx, monitor); err != nil {
		t.Fatalf("create monitor: %v", err)
	}

	from := now
	to := now.Add(15 * time.Minute)

	results := []domain.ProbeResult{
		{MonitorID: monitor.ID, Status: domain.ProbeStatusSuccess, LatencyMs: 100, CheckedAt: now.Add(time.Minute)},
		{MonitorID: monitor.ID, Status: domain.ProbeStatusSuccess, LatencyMs: 200, CheckedAt: now.Add(2 * time.Minute)},
		{MonitorID: monitor.ID, Status: domain.ProbeStatusFailure, LatencyMs: 999, CheckedAt: now.Add(3 * time.Minute)},

		{MonitorID: monitor.ID, Status: domain.ProbeStatusSuccess, LatencyMs: 300, CheckedAt: now.Add(6 * time.Minute)},
		{MonitorID: monitor.ID, Status: domain.ProbeStatusSuccess, LatencyMs: 400, CheckedAt: now.Add(7 * time.Minute)},
	}

	for _, result := range results {
		if err := NewProbeResultRepository(db).Create(ctx, result); err != nil {
			t.Fatalf("create probe result: %v", err)
		}
	}

	buckets, err := repo.GetLatencyTimeline(
		ctx,
		monitor.ID,
		from,
		to,
		5*time.Minute,
	)
	if err != nil {
		t.Fatalf("get latency timeline: %v", err)
	}

	if len(buckets) != 3 {
		t.Fatalf("expected 3 buckets, got %d", len(buckets))
	}

	first := buckets[0]

	if first.SampleCount != 2 {
		t.Errorf("first bucket sample count: expected 2, got %d", first.SampleCount)
	}
	if first.AverageMs != 150 {
		t.Errorf("first bucket average: expected 150, got %f", first.AverageMs)
	}
	if first.MinMs != 100 || first.MaxMs != 200 {
		t.Errorf("first bucket min/max: expected 100/200, got %d/%d", first.MinMs, first.MaxMs)
	}
	if first.P50Ms != 150 {
		t.Errorf("first bucket P50: expected 150, got %f", first.P50Ms)
	}

	second := buckets[1]

	if second.SampleCount != 2 {
		t.Errorf("second bucket sample count: expected 2, got %d", second.SampleCount)
	}
	if second.AverageMs != 350 {
		t.Errorf("second bucket average: expected 350, got %f", second.AverageMs)
	}
	if second.MinMs != 300 || second.MaxMs != 400 {
		t.Errorf("second bucket min/max: expected 300/400, got %d/%d", second.MinMs, second.MaxMs)
	}

	third := buckets[2]

	if third.SampleCount != 0 {
		t.Errorf("third bucket sample count: expected 0, got %d", third.SampleCount)
	}
	if third.AverageMs != 0 || third.MinMs != 0 || third.MaxMs != 0 {
		t.Errorf("empty bucket should have zero latency metrics")
	}
}

func TestAnalyticsRepositoryLatencyTimelinePartialBucket(t *testing.T) {
	db, monitorRepo := setupIntegrationDB(t)
	repo := NewAnalyticsRepository(db)

	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Minute)

	monitor := &domain.Monitor{
		Name:              "Partial Latency Bucket Test",
		URL:               "https://example.com",
		IntervalSeconds:   60,
		TimeoutMs:         5000,
		FailureThreshold:  domain.DefaultFailureThreshold,
		RecoveryThreshold: domain.DefaultRecoveryThreshold,
		Enabled:           true,
	}

	if err := monitorRepo.Create(ctx, monitor); err != nil {
		t.Fatalf("create monitor: %v", err)
	}

	from := now
	to := now.Add(12 * time.Minute)

	result := domain.ProbeResult{
		MonitorID: monitor.ID,
		Status:    domain.ProbeStatusSuccess,
		LatencyMs: 250,
		CheckedAt: now.Add(11 * time.Minute),
	}

	if err := NewProbeResultRepository(db).Create(ctx, result); err != nil {
		t.Fatalf("create probe result: %v", err)
	}

	buckets, err := repo.GetLatencyTimeline(
		ctx,
		monitor.ID,
		from,
		to,
		5*time.Minute,
	)
	if err != nil {
		t.Fatalf("get latency timeline: %v", err)
	}

	if len(buckets) != 3 {
		t.Fatalf("expected 3 buckets, got %d", len(buckets))
	}

	last := buckets[2]

	if !last.To.Equal(to) {
		t.Errorf("last bucket end: expected %v, got %v", to, last.To)
	}

	if last.SampleCount != 1 {
		t.Errorf("last bucket sample count: expected 1, got %d", last.SampleCount)
	}

	if last.AverageMs != 250 {
		t.Errorf("last bucket average: expected 250, got %f", last.AverageMs)
	}
}

func TestAnalyticsRepositoryLatencyTimelineInvalidInput(t *testing.T) {
	db, _ := setupIntegrationDB(t)
	repo := NewAnalyticsRepository(db)

	ctx := context.Background()
	now := time.Now().UTC()

	_, err := repo.GetLatencyTimeline(
		ctx,
		"00000000-0000-0000-0000-000000000000",
		now,
		now,
		5*time.Minute,
	)
	if err == nil {
		t.Fatal("expected error for invalid time range")
	}

	_, err = repo.GetLatencyTimeline(
		ctx,
		"00000000-0000-0000-0000-000000000000",
		now,
		now.Add(time.Hour),
		0,
	)
	if err == nil {
		t.Fatal("expected error for zero bucket size")
	}

	_, err = repo.GetLatencyTimeline(
		ctx,
		"00000000-0000-0000-0000-000000000000",
		now,
		now.Add(time.Hour),
		-5*time.Minute,
	)
	if err == nil {
		t.Fatal("expected error for negative bucket size")
	}
}

func TestAnalyticsRepositoryLatencyTimelineOnlyFailures(t *testing.T) {
	db, monitorRepo := setupIntegrationDB(t)
	repo := NewAnalyticsRepository(db)

	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Minute)

	monitor := &domain.Monitor{
		Name:              "Latency Only Failures Test",
		URL:               "https://example.com",
		IntervalSeconds:   60,
		TimeoutMs:         5000,
		FailureThreshold:  domain.DefaultFailureThreshold,
		RecoveryThreshold: domain.DefaultRecoveryThreshold,
		Enabled:           true,
	}

	if err := monitorRepo.Create(ctx, monitor); err != nil {
		t.Fatalf("create monitor: %v", err)
	}

	from := now
	to := now.Add(10 * time.Minute)

	resultRepo := NewProbeResultRepository(db)

	for i := 1; i <= 2; i++ {
		result := domain.ProbeResult{
			MonitorID: monitor.ID,
			Status:    domain.ProbeStatusFailure,
			LatencyMs: 500,
			CheckedAt: now.Add(time.Duration(i) * time.Minute),
		}

		if err := resultRepo.Create(ctx, result); err != nil {
			t.Fatalf("create probe result: %v", err)
		}
	}

	buckets, err := repo.GetLatencyTimeline(
		ctx,
		monitor.ID,
		from,
		to,
		5*time.Minute,
	)
	if err != nil {
		t.Fatalf("get latency timeline: %v", err)
	}

	if len(buckets) != 2 {
		t.Fatalf("expected 2 buckets, got %d", len(buckets))
	}

	for i, bucket := range buckets {
		if bucket.SampleCount != 0 {
			t.Errorf(
				"bucket %d: expected 0 samples, got %d",
				i,
				bucket.SampleCount,
			)
		}

		if bucket.AverageMs != 0 ||
			bucket.MinMs != 0 ||
			bucket.MaxMs != 0 ||
			bucket.P50Ms != 0 ||
			bucket.P95Ms != 0 ||
			bucket.P99Ms != 0 {
			t.Errorf(
				"bucket %d: expected zero latency statistics, got %+v",
				i,
				bucket,
			)
		}
	}
}
