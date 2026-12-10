package worker

import (
	"testing"
	"time"

	"github.com/askii12/api-observatory/internal/domain"
)

func TestDefaultConfig(t *testing.T) {
	config := DefaultConfig("worker-1")

	if err := config.Validate(); err != nil {
		t.Fatalf("expected valid config, got error: %v", err)
	}

	if config.Concurrency != 5 {
		t.Errorf("expected concurrency 5, got %d", config.Concurrency)
	}

	if config.BatchSize != 20 {
		t.Errorf("expected batch size 20, got %d", config.BatchSize)
	}
}

func TestConfigValidateRejectsInvalidValues(t *testing.T) {
	tests := []struct {
		name   string
		modify func(*Config)
	}{
		{
			name: "empty worker ID",
			modify: func(c *Config) {
				c.WorkerID = ""
			},
		},
		{
			name: "zero poll interval",
			modify: func(c *Config) {
				c.PollInterval = 0
			},
		},
		{
			name: "zero batch size",
			modify: func(c *Config) {
				c.BatchSize = 0
			},
		},
		{
			name: "zero concurrency",
			modify: func(c *Config) {
				c.Concurrency = 0
			},
		},
		{
			name: "invalid lease duration",
			modify: func(c *Config) {
				c.LeaseDuration = 0
			},
		},
		{
			name: "zero shutdown timeout",
			modify: func(c *Config) {
				c.ShutdownTimeout = 0
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			config := DefaultConfig("worker-1")
			tt.modify(&config)

			if err := config.Validate(); err == nil {
				t.Fatal("expected validation error, got nil")
			}
		})
	}
}

func TestConfigAcceptsMinimumLeaseDuration(t *testing.T) {
	config := DefaultConfig("worker-1")
	config.LeaseDuration = MinLeaseDuration

	if err := config.Validate(); err != nil {
		t.Fatalf("expected valid config, got error: %v", err)
	}
}

// A lease shorter than the longest probe could expire mid-probe and let a
// second worker probe the same monitor.
func TestConfigRejectsLeaseShorterThanLongestProbe(t *testing.T) {
	if want := 40 * time.Second; MinLeaseDuration != want {
		t.Fatalf("MinLeaseDuration = %s, want %s (30s probe timeout + 10s margin)", MinLeaseDuration, want)
	}

	for _, lease := range []time.Duration{
		time.Microsecond,
		time.Duration(domain.MaxMonitorTimeoutMs) * time.Millisecond,
		MinLeaseDuration - time.Millisecond,
	} {
		config := DefaultConfig("worker-1")
		config.LeaseDuration = lease

		if err := config.Validate(); err == nil {
			t.Errorf("Validate() accepted lease duration %s, want error", lease)
		}
	}
}
