package postgres

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/askii12/api-observatory/internal/domain"
)

func TestAnalyticsRepositoryMixedResults(t *testing.T) {
	db, monitorRepo := setupIntegrationDB(t)
	repo := NewAnalyticsRepository(db)

	monitor := createTestMonitor(t, monitorRepo)

	from := time.Now().UTC().Truncate(time.Microsecond)
	to := from.Add(time.Hour)

	results := []domain.ProbeResult{
		{
			MonitorID: monitor.ID,
			Status:    domain.ProbeStatusSuccess,
			LatencyMs: 100,
			CheckedAt: from.Add(time.Minute),
		},
		{
			MonitorID: monitor.ID,
			Status:    domain.ProbeStatusSuccess,
			LatencyMs: 200,
			CheckedAt: from.Add(2 * time.Minute),
		},
		{
			MonitorID: monitor.ID,
			Status:    domain.ProbeStatusFailure,
			LatencyMs: 999,
			CheckedAt: from.Add(3 * time.Minute),
		},
		{
			MonitorID: monitor.ID,
			Status:    domain.ProbeStatusSuccess,
			LatencyMs: 300,
			CheckedAt: from.Add(4 * time.Minute),
		},
		{
			MonitorID: monitor.ID,
			Status:    domain.ProbeStatusSuccess,
			LatencyMs: 400,
			CheckedAt: from.Add(5 * time.Minute),
		},
	}

	resultRepo := NewProbeResultRepository(db)

	for _, result := range results {
		if err := resultRepo.Create(context.Background(), result); err != nil {
			t.Fatalf("create probe result: %v", err)
		}
	}

	metrics, err := repo.GetMonitorMetrics(
		context.Background(),
		monitor.ID,
		from,
		to,
	)
	if err != nil {
		t.Fatalf("get monitor metrics: %v", err)
	}

	if metrics.TotalChecks != 5 {
		t.Errorf("expected 5 total checks, got %d", metrics.TotalChecks)
	}

	if metrics.SuccessChecks != 4 {
		t.Errorf("expected 4 successful checks, got %d", metrics.SuccessChecks)
	}

	if metrics.FailedChecks != 1 {
		t.Errorf("expected 1 failed check, got %d", metrics.FailedChecks)
	}

	if metrics.SuccessRate == nil || math.Abs(*metrics.SuccessRate-80) > 0.001 {
		t.Errorf("expected success rate 80, got %v", metrics.SuccessRate)
	}

	if metrics.Latency == nil {
		t.Fatal("expected latency metrics")
	}

	latency := metrics.Latency

	if latency.SampleCount != 4 {
		t.Errorf("expected 4 latency samples, got %d", latency.SampleCount)
	}

	if latency.AverageMs != 250 {
		t.Errorf("expected average 250, got %f", latency.AverageMs)
	}

	if latency.MinMs != 100 {
		t.Errorf("expected minimum 100, got %d", latency.MinMs)
	}

	if latency.MaxMs != 400 {
		t.Errorf("expected maximum 400, got %d", latency.MaxMs)
	}

	if latency.P50Ms != 250 {
		t.Errorf("expected P50 250, got %f", latency.P50Ms)
	}

	if latency.P95Ms != 385 {
		t.Errorf("expected P95 385, got %f", latency.P95Ms)
	}

	if latency.P99Ms != 397 {
		t.Errorf("expected P99 397, got %f", latency.P99Ms)
	}
}

func TestAnalyticsRepositoryOnlyFailures(t *testing.T) {
	db, monitorRepo := setupIntegrationDB(t)
	repo := NewAnalyticsRepository(db)

	monitor := createTestMonitor(t, monitorRepo)
	resultRepo := NewProbeResultRepository(db)

	now := time.Now().UTC().Truncate(time.Microsecond)

	for i := 0; i < 3; i++ {
		result := domain.ProbeResult{
			MonitorID: monitor.ID,
			Status:    domain.ProbeStatusFailure,
			LatencyMs: 500,
			CheckedAt: now.Add(time.Duration(i) * time.Minute),
		}

		if err := resultRepo.Create(context.Background(), result); err != nil {
			t.Fatalf("create probe result: %v", err)
		}
	}

	metrics, err := repo.GetMonitorMetrics(
		context.Background(),
		monitor.ID,
		now.Add(-time.Minute),
		now.Add(time.Hour),
	)
	if err != nil {
		t.Fatalf("get monitor metrics: %v", err)
	}

	if metrics.TotalChecks != 3 {
		t.Errorf("expected 3 total checks, got %d", metrics.TotalChecks)
	}

	if metrics.SuccessChecks != 0 {
		t.Errorf("expected 0 successful checks, got %d", metrics.SuccessChecks)
	}

	if metrics.FailedChecks != 3 {
		t.Errorf("expected 3 failed checks, got %d", metrics.FailedChecks)
	}

	if metrics.SuccessRate == nil || *metrics.SuccessRate != 0 {
		t.Errorf("expected success rate 0, got %v", metrics.SuccessRate)
	}

	if metrics.Latency != nil {
		t.Errorf("expected nil latency metrics, got %+v", metrics.Latency)
	}
}

func TestAnalyticsRepositoryEmpty(t *testing.T) {
	db, monitorRepo := setupIntegrationDB(t)
	repo := NewAnalyticsRepository(db)

	monitor := createTestMonitor(t, monitorRepo)

	from := time.Now().UTC().Truncate(time.Microsecond)
	to := from.Add(time.Hour)

	metrics, err := repo.GetMonitorMetrics(
		context.Background(),
		monitor.ID,
		from,
		to,
	)
	if err != nil {
		t.Fatalf("get monitor metrics: %v", err)
	}

	if metrics.TotalChecks != 0 {
		t.Errorf("expected 0 total checks, got %d", metrics.TotalChecks)
	}

	if metrics.SuccessChecks != 0 {
		t.Errorf("expected 0 successful checks, got %d", metrics.SuccessChecks)
	}

	if metrics.FailedChecks != 0 {
		t.Errorf("expected 0 failed checks, got %d", metrics.FailedChecks)
	}

	if metrics.SuccessRate != nil {
		t.Errorf("expected nil success rate, got %v", *metrics.SuccessRate)
	}

	if metrics.Latency != nil {
		t.Errorf("expected nil latency metrics, got %+v", metrics.Latency)
	}
}

func TestAnalyticsRepositoryTimeBoundaries(t *testing.T) {
	db, monitorRepo := setupIntegrationDB(t)
	repo := NewAnalyticsRepository(db)

	monitor := createTestMonitor(t, monitorRepo)
	resultRepo := NewProbeResultRepository(db)

	from := time.Now().UTC().Truncate(time.Microsecond)
	to := from.Add(time.Hour)

	results := []domain.ProbeResult{
		{
			MonitorID: monitor.ID,
			Status:    domain.ProbeStatusSuccess,
			LatencyMs: 100,
			CheckedAt: from.Add(-time.Second),
		},
		{
			MonitorID: monitor.ID,
			Status:    domain.ProbeStatusSuccess,
			LatencyMs: 200,
			CheckedAt: from,
		},
		{
			MonitorID: monitor.ID,
			Status:    domain.ProbeStatusSuccess,
			LatencyMs: 300,
			CheckedAt: to.Add(-time.Second),
		},
		{
			MonitorID: monitor.ID,
			Status:    domain.ProbeStatusSuccess,
			LatencyMs: 400,
			CheckedAt: to,
		},
	}

	for _, result := range results {
		if err := resultRepo.Create(context.Background(), result); err != nil {
			t.Fatalf("create probe result: %v", err)
		}
	}

	metrics, err := repo.GetMonitorMetrics(
		context.Background(),
		monitor.ID,
		from,
		to,
	)
	if err != nil {
		t.Fatalf("get monitor metrics: %v", err)
	}

	if metrics.TotalChecks != 2 {
		t.Errorf("expected 2 checks inside time range, got %d", metrics.TotalChecks)
	}

	if metrics.Latency == nil {
		t.Fatal("expected latency metrics")
	}

	if metrics.Latency.MinMs != 200 || metrics.Latency.MaxMs != 300 {
		t.Errorf(
			"expected latency range 200-300, got %d-%d",
			metrics.Latency.MinMs,
			metrics.Latency.MaxMs,
		)
	}
}

func TestAnalyticsRepositoryInvalidTimeRange(t *testing.T) {
	db, _ := setupIntegrationDB(t)
	repo := NewAnalyticsRepository(db)

	now := time.Now().UTC()

	_, err := repo.GetMonitorMetrics(
		context.Background(),
		"00000000-0000-0000-0000-000000000000",
		now,
		now.Add(-time.Hour),
	)

	if err == nil {
		t.Fatal("expected error for invalid time range")
	}
}
