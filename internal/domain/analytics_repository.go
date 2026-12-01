package domain

import (
	"context"
	"time"
)

type AnalyticsRepository interface {
	GetMonitorMetrics(
		ctx context.Context,
		monitorID string,
		from time.Time,
		to time.Time,
	) (*MonitorMetrics, error)
	GetLatencyTimeline(
		ctx context.Context,
		monitorID string,
		from time.Time,
		to time.Time,
		bucketSize time.Duration,
	) ([]LatencyBucket, error)

	GetAvailabilityTimeline(
		ctx context.Context,
		monitorID string,
		from time.Time,
		to time.Time,
		bucketSize time.Duration,
	) ([]AvailabilityBucket, error)
}
