package postgres

import (
	"context"
	"testing"
	"time"

	"github.com/askii12/api-observatory/internal/domain"
)

func TestAnalyticsRepositoryAvailabilityTimeline(t *testing.T) {
	db, monitorRepo := setupIntegrationDB(t)
	repo := NewAnalyticsRepository(db)
	resultRepo := NewProbeResultRepository(db)

	monitor := createTestMonitor(t, monitorRepo)

	from := time.Now().UTC().Truncate(time.Microsecond)
	to := from.Add(15 * time.Minute)

	results := []domain.ProbeResult{
		{
			MonitorID: monitor.ID,
			Status:    domain.ProbeStatusSuccess,
			LatencyMs: 100,
			CheckedAt: from.Add(time.Minute),
		},
		{
			MonitorID: monitor.ID,
			Status:    domain.ProbeStatusFailure,
			LatencyMs: 500,
			CheckedAt: from.Add(2 * time.Minute),
		},
		{
			MonitorID: monitor.ID,
			Status:    domain.ProbeStatusSuccess,
			LatencyMs: 120,
			CheckedAt: from.Add(6 * time.Minute),
		},
		{
			MonitorID: monitor.ID,
			Status:    domain.ProbeStatusSuccess,
			LatencyMs: 130,
			CheckedAt: from.Add(11 * time.Minute),
		},
	}

	for _, result := range results {
		if err := resultRepo.Create(context.Background(), result); err != nil {
			t.Fatalf("create probe result: %v", err)
		}
	}

	buckets, err := repo.GetAvailabilityTimeline(
		context.Background(),
		monitor.ID,
		from,
		to,
		5*time.Minute,
	)
	if err != nil {
		t.Fatalf("get availability timeline: %v", err)
	}

	if len(buckets) != 3 {
		t.Fatalf("expected 3 buckets, got %d", len(buckets))
	}

	if buckets[0].TotalChecks != 2 {
		t.Errorf("expected 2 checks in first bucket, got %d", buckets[0].TotalChecks)
	}

	if buckets[0].SuccessChecks != 1 || buckets[0].FailedChecks != 1 {
		t.Errorf(
			"expected 1 success and 1 failure in first bucket, got %d and %d",
			buckets[0].SuccessChecks,
			buckets[0].FailedChecks,
		)
	}

	if buckets[0].AvailabilityRate == nil || *buckets[0].AvailabilityRate != 50 {
		t.Errorf("expected availability 50, got %v", buckets[0].AvailabilityRate)
	}

	if buckets[1].TotalChecks != 1 {
		t.Errorf("expected 1 check in second bucket, got %d", buckets[1].TotalChecks)
	}

	if buckets[1].AvailabilityRate == nil || *buckets[1].AvailabilityRate != 100 {
		t.Errorf("expected availability 100, got %v", buckets[1].AvailabilityRate)
	}

	if buckets[2].TotalChecks != 1 {
		t.Errorf("expected 1 check in third bucket, got %d", buckets[2].TotalChecks)
	}

	if buckets[2].AvailabilityRate == nil || *buckets[2].AvailabilityRate != 100 {
		t.Errorf("expected availability 100, got %v", buckets[2].AvailabilityRate)
	}
}

func TestAnalyticsRepositoryAvailabilityTimelineEmptyBucket(t *testing.T) {
	db, monitorRepo := setupIntegrationDB(t)
	repo := NewAnalyticsRepository(db)
	resultRepo := NewProbeResultRepository(db)

	monitor := createTestMonitor(t, monitorRepo)

	from := time.Now().UTC().Truncate(time.Microsecond)
	to := from.Add(15 * time.Minute)

	result := domain.ProbeResult{
		MonitorID: monitor.ID,
		Status:    domain.ProbeStatusSuccess,
		LatencyMs: 100,
		CheckedAt: from.Add(time.Minute),
	}

	if err := resultRepo.Create(context.Background(), result); err != nil {
		t.Fatalf("create probe result: %v", err)
	}

	buckets, err := repo.GetAvailabilityTimeline(
		context.Background(),
		monitor.ID,
		from,
		to,
		5*time.Minute,
	)
	if err != nil {
		t.Fatalf("get availability timeline: %v", err)
	}

	if len(buckets) != 3 {
		t.Fatalf("expected 3 buckets, got %d", len(buckets))
	}

	emptyBucket := buckets[1]

	if emptyBucket.TotalChecks != 0 {
		t.Errorf("expected empty bucket, got %d checks", emptyBucket.TotalChecks)
	}

	if emptyBucket.AvailabilityRate != nil {
		t.Errorf("expected nil availability rate, got %v", *emptyBucket.AvailabilityRate)
	}
}

func TestAnalyticsRepositoryAvailabilityTimelinePartialBucket(t *testing.T) {
	db, monitorRepo := setupIntegrationDB(t)
	repo := NewAnalyticsRepository(db)
	resultRepo := NewProbeResultRepository(db)

	monitor := createTestMonitor(t, monitorRepo)

	from := time.Now().UTC().Truncate(time.Microsecond)
	to := from.Add(12 * time.Minute)

	result := domain.ProbeResult{
		MonitorID: monitor.ID,
		Status:    domain.ProbeStatusSuccess,
		LatencyMs: 100,
		CheckedAt: from.Add(11 * time.Minute),
	}

	if err := resultRepo.Create(context.Background(), result); err != nil {
		t.Fatalf("create probe result: %v", err)
	}

	buckets, err := repo.GetAvailabilityTimeline(
		context.Background(),
		monitor.ID,
		from,
		to,
		5*time.Minute,
	)
	if err != nil {
		t.Fatalf("get availability timeline: %v", err)
	}

	if len(buckets) != 3 {
		t.Fatalf("expected 3 buckets, got %d", len(buckets))
	}

	expectedEnd := to

	if !buckets[2].To.Equal(expectedEnd) {
		t.Errorf("expected final bucket end %v, got %v", expectedEnd, buckets[2].To)
	}

	if buckets[2].TotalChecks != 1 {
		t.Errorf("expected 1 check in final bucket, got %d", buckets[2].TotalChecks)
	}
}

func TestAnalyticsRepositoryAvailabilityTimelineInvalidInput(t *testing.T) {
	db, _ := setupIntegrationDB(t)
	repo := NewAnalyticsRepository(db)

	now := time.Now().UTC()

	tests := []struct {
		name       string
		from       time.Time
		to         time.Time
		bucketSize time.Duration
	}{
		{
			name:       "invalid time range",
			from:       now,
			to:         now.Add(-time.Hour),
			bucketSize: 5 * time.Minute,
		},
		{
			name:       "zero bucket size",
			from:       now,
			to:         now.Add(time.Hour),
			bucketSize: 0,
		},
		{
			name:       "negative bucket size",
			from:       now,
			to:         now.Add(time.Hour),
			bucketSize: -time.Minute,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := repo.GetAvailabilityTimeline(
				context.Background(),
				"00000000-0000-0000-0000-000000000000",
				tt.from,
				tt.to,
				tt.bucketSize,
			)

			if err == nil {
				t.Fatal("expected error")
			}
		})
	}
}
func TestAnalyticsRepositoryAvailabilityTimelineOnlyFailures(t *testing.T) {
	db, monitorRepo := setupIntegrationDB(t)
	repo := NewAnalyticsRepository(db)

	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Minute)

	monitor := &domain.Monitor{
		Name:              "Availability Only Failures Test",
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

	// Создаём по одной неуспешной проверке в каждом bucket.
	for _, offset := range []time.Duration{
		1 * time.Minute,
		6 * time.Minute,
	} {
		result := domain.ProbeResult{
			MonitorID: monitor.ID,
			Status:    domain.ProbeStatusFailure,
			LatencyMs: 500,
			CheckedAt: now.Add(offset),
		}

		if err := resultRepo.Create(ctx, result); err != nil {
			t.Fatalf("create probe result: %v", err)
		}
	}

	buckets, err := repo.GetAvailabilityTimeline(
		ctx,
		monitor.ID,
		from,
		to,
		5*time.Minute,
	)
	if err != nil {
		t.Fatalf("get availability timeline: %v", err)
	}

	if len(buckets) != 2 {
		t.Fatalf("expected 2 buckets, got %d", len(buckets))
	}

	for i, bucket := range buckets {
		if bucket.TotalChecks != 1 {
			t.Errorf(
				"bucket %d: expected 1 total check, got %d",
				i,
				bucket.TotalChecks,
			)
		}

		if bucket.AvailabilityRate == nil {
			t.Errorf("bucket %d: expected availability rate 0, got nil", i)
			continue
		}

		if *bucket.AvailabilityRate != 0 {
			t.Errorf(
				"bucket %d: expected availability rate 0, got %f",
				i,
				*bucket.AvailabilityRate,
			)
		}
	}
}
