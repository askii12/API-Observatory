package domain

import (
	"context"
	"errors"
	"time"
)

// ErrLeaseLost is returned by Complete and Release when the caller no longer
// owns the monitor lease: it expired, another worker reclaimed it, or the
// monitor was deleted. The current attempt is void, but this is an expected
// condition in a multi-worker system, not a failure of the worker itself.
var ErrLeaseLost = errors.New("monitor lease lost")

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
