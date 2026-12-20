package domain

import (
	"context"
	"errors"
	"time"
)

// Limits for Monitor.TimeoutMs, enforced by the API and by a database CHECK
// constraint. The worker relies on the maximum to size its leases.
const (
	MinMonitorTimeoutMs = 500
	MaxMonitorTimeoutMs = 30000
)

type Monitor struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	URL             string `json:"url"`
	IntervalSeconds int    `json:"interval_seconds"`
	TimeoutMs       int    `json:"timeout_ms"`
	Enabled         bool   `json:"enabled"`
	// Alerting (ADR-0004): an incident opens after FailureThreshold consecutive
	// failed probes and resolves after RecoveryThreshold successful ones.
	AlertsEnabled     bool `json:"alerts_enabled"`
	FailureThreshold  int  `json:"failure_threshold"`
	RecoveryThreshold int  `json:"recovery_threshold"`
	// SLOTarget is the availability objective in percent (ADR-0008), or nil
	// for no SLO.
	SLOTarget *float64 `json:"slo_target"`
	// Public monitors are shown on the public status page (ADR-0013),
	// under PublicName when set, else Name.
	Public     bool    `json:"public"`
	PublicName *string `json:"public_name"`
	// TLSExpiryDays opens a tls_expiry incident when the certificate expires
	// within this many days; 0 turns it off (ADR-0017).
	TLSExpiryDays int `json:"tls_expiry_days"`
	// Response assertions (ADR-0019): the codes a check expects, empty for
	// any 2xx or 3xx, never nil; and text the body must contain, or nil.
	ExpectedStatusCodes []int   `json:"expected_status_codes"`
	BodyContains        *string `json:"body_contains"`
	// Method is GET or HEAD; Headers are sent with every check, their
	// values write-only (ADR-0021).
	Method  string          `json:"method"`
	Headers []RequestHeader `json:"headers"`
	// Tags are internal labels for filtering, sorted, never nil; StatusGroup
	// arranges the public status page (ADR-0022).
	Tags        []string `json:"tags"`
	StatusGroup *string  `json:"status_group"`
	// ReminderMinutes repeats the notification of an open, unacknowledged
	// down incident this often; 0 turns it off (ADR-0023).
	ReminderMinutes int       `json:"reminder_minutes"`
	NextRunAt       time.Time `json:"next_run_at"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
}

// MaxPublicNameLength bounds Monitor.PublicName, in characters.
const MaxPublicNameLength = 100

// TLS expiry warning limits (ADR-0017). The database enforces the same.
const (
	DefaultTLSExpiryDays = 14
	MaxTLSExpiryDays     = 365
)

// ErrNotFound is returned when the requested entity does not exist. Repositories
// return it (possibly wrapped) instead of storage-specific errors such as
// sql.ErrNoRows, so callers do not depend on the storage implementation.
var ErrNotFound = errors.New("not found")

// MonitorRepository stores monitors. GetByID, Update and Delete return
// ErrNotFound when no monitor has the given ID.
type MonitorRepository interface {
	Create(ctx context.Context, monitor *Monitor) error
	// List returns monitors newest first; with tags, only those that have
	// every one of them (ADR-0022).
	List(ctx context.Context, tags []string) ([]Monitor, error)
	MonitorTagLister
	GetByID(ctx context.Context, id string) (*Monitor, error)
	Update(ctx context.Context, monitor *Monitor) error
	Delete(ctx context.Context, id string) error
}
