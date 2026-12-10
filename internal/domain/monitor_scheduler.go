package domain

import (
	"context"
	"errors"
	"time"
)

// ErrLeaseLost is returned when the caller no longer owns a lease on a monitor
// or a notification: it expired, another worker reclaimed it, or the row was
// deleted. The current attempt is void, but this is an expected
// condition in a multi-worker system, not a failure of the worker itself.
var ErrLeaseLost = errors.New("lease lost")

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
