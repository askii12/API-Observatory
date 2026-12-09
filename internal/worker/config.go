package worker

import (
	"fmt"
	"time"
)

type Config struct {
	WorkerID      string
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

	if c.PollInterval <= 0 {
		return fmt.Errorf("poll interval must be positive")
	}

	if c.BatchSize <= 0 {
		return fmt.Errorf("batch size must be positive")
	}

	if c.Concurrency <= 0 {
		return fmt.Errorf("concurrency must be positive")
	}

	if c.LeaseDuration < time.Microsecond {
		return fmt.Errorf("lease duration must be at least one microsecond")
	}

	if c.ShutdownTimeout <= 0 {
		return fmt.Errorf("shutdown timeout must be positive")
	}

	return nil
}
