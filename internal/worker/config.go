package worker

import (
	"fmt"
	"time"

	"github.com/askii12/api-observatory/internal/domain"
)

// leaseSafetyMargin is the time a lease must outlast the longest probe, for
// saving the result and completing the lease after the probe returns.
const leaseSafetyMargin = 10 * time.Second

// MinLeaseDuration is the shortest valid LeaseDuration.
//
// A worker claims at most Concurrency monitors per poll and starts them all at
// once, so a lease covers one probe, bounded by the monitor timeout, plus
// persistence. A shorter lease could expire while the probe is still running:
// another worker would then claim the monitor and probe it a second time, and
// the first worker would fail to complete it (domain.ErrLeaseLost).
const MinLeaseDuration = time.Duration(domain.MaxMonitorTimeoutMs)*time.Millisecond + leaseSafetyMargin

type Config struct {
	WorkerID string
	// Location is where this worker checks from (ADR-0011): every monitor
	// is checked once per location.
	Location      string
	PollInterval  time.Duration
	BatchSize     int
	Concurrency   int
	LeaseDuration time.Duration

	// ShutdownTimeout is how long in-flight probes may keep running after
	// shutdown starts. Probes still running after that are cancelled.
	ShutdownTimeout time.Duration
}

func DefaultConfig(workerID string) Config {
	return Config{
		WorkerID:        workerID,
		Location:        domain.DefaultLocation,
		PollInterval:    5 * time.Second,
		BatchSize:       20,
		Concurrency:     5,
		LeaseDuration:   60 * time.Second,
		ShutdownTimeout: 30 * time.Second,
	}
}

func (c Config) Validate() error {
	if c.WorkerID == "" {
		return fmt.Errorf("worker ID must not be empty")
	}

	if !domain.ValidLocation(c.Location) {
		return fmt.Errorf("location must be 1 to 32 lower-case letters, digits or inner hyphens, got %q", c.Location)
	}

	if c.PollInterval <= 0 {
		return fmt.Errorf("poll interval must be positive")
	}

	if c.BatchSize <= 0 {
		return fmt.Errorf("batch size must be positive")
	}

	if c.Concurrency <= 0 {
		return fmt.Errorf("concurrency must be positive")
	}

	if c.LeaseDuration < MinLeaseDuration {
		return fmt.Errorf(
			"lease duration must be at least %s (longest probe timeout plus %s to save the result)",
			MinLeaseDuration,
			leaseSafetyMargin,
		)
	}

	if c.ShutdownTimeout <= 0 {
		return fmt.Errorf("shutdown timeout must be positive")
	}

	return nil
}
