package domain

import (
	"context"
	"time"
)

type MonitorScheduler interface {
	ClaimDue(
		ctx context.Context,
		workerID string,
		limit int,
		leaseDuration time.Duration,
	) ([]Monitor, error)

	Complete(
		ctx context.Context,
		monitorID string,
		workerID string,
	) error

	Release(
		ctx context.Context,
		monitorID string,
		workerID string,
		retryAfter time.Duration,
	) error
}
