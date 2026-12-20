// Package retention deletes data past its retention (ADR-0005).
package retention

import (
	"errors"
	"fmt"
	"time"
)

const (
	// DefaultRetention applies to probe results and settled notifications.
	DefaultRetention = 30 * 24 * time.Hour

	// DefaultAuditRetention applies to the audit log (ADR-0020).
	DefaultAuditRetention = 365 * 24 * time.Hour

	// MinProbeResultRetention is the analytics window: analytics over the
	// last 7 days needs 7 days of results.
	MinProbeResultRetention = 7 * 24 * time.Hour
)

// Config sets how long data is kept. Zero keeps it forever.
type Config struct {
	ProbeResults  time.Duration
	Notifications time.Duration
	AuditLog      time.Duration
}

func DefaultConfig() Config {
	return Config{ProbeResults: DefaultRetention, Notifications: DefaultRetention, AuditLog: DefaultAuditRetention}
}

func (c Config) Validate() error {
	var errs []error
	if c.ProbeResults < 0 || (c.ProbeResults > 0 && c.ProbeResults < MinProbeResultRetention) {
		errs = append(errs, fmt.Errorf(
			"probe result retention must be 0 (keep forever) or at least %s, the analytics window",
			MinProbeResultRetention,
		))
	}
	if c.Notifications < 0 {
		errs = append(errs, errors.New("notification retention must not be negative"))
	}
	if c.AuditLog < 0 {
		errs = append(errs, errors.New("audit log retention must not be negative"))
	}
	return errors.Join(errs...)
}
