package domain

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"
)

// Maintenance windows (ADR-0016). While a window covers a monitor no
// incident opens for it, and its checks are recorded with the maintenance
// mark, which leaves them out of availability and the SLO.

const (
	// MaxMaintenanceTitleLength bounds a window's title, in characters.
	MaxMaintenanceTitleLength = 100
	// MaxMaintenanceDuration bounds a window's length.
	MaxMaintenanceDuration = 7 * 24 * time.Hour
	// MaxMaintenanceMonitors bounds the monitors one window covers.
	MaxMaintenanceMonitors = 1000
	// StatusMaintenanceHorizon is how far ahead the status page lists
	// upcoming windows.
	StatusMaintenanceHorizon = 7 * 24 * time.Hour
	// MaintenanceExpiry is how long ended windows are kept.
	MaintenanceExpiry = 90 * 24 * time.Hour
)

// MaintenanceState is where a window stands at a given time.
type MaintenanceState string

const (
	MaintenanceUpcoming MaintenanceState = "upcoming"
	MaintenanceActive   MaintenanceState = "active"
	MaintenanceEnded    MaintenanceState = "ended"
)

// ErrMaintenanceEnded: a window that has ended cannot change.
var ErrMaintenanceEnded = errors.New("maintenance window has ended")

// ErrUnknownMonitor: a window names a monitor that does not exist.
var ErrUnknownMonitor = errors.New("unknown monitor")

// MaintenanceWindow covers its monitors from StartsAt (inclusive) to EndsAt
// (exclusive).
type MaintenanceWindow struct {
	ID         string    `json:"id"`
	Title      string    `json:"title"`
	StartsAt   time.Time `json:"starts_at"`
	EndsAt     time.Time `json:"ends_at"`
	MonitorIDs []string  `json:"monitor_ids"`
	// State is computed when the window is read.
	State     MaintenanceState `json:"state"`
	CreatedAt time.Time        `json:"created_at"`
	UpdatedAt time.Time        `json:"updated_at"`
}

// StateAt reports where the window stands at t.
func (w MaintenanceWindow) StateAt(t time.Time) MaintenanceState {
	switch {
	case t.Before(w.StartsAt):
		return MaintenanceUpcoming
	case t.Before(w.EndsAt):
		return MaintenanceActive
	default:
		return MaintenanceEnded
	}
}

// Normalize trims the title, converts the times to UTC and drops duplicate
// monitor IDs, keeping the first of each.
func (w *MaintenanceWindow) Normalize() {
	w.Title = strings.TrimSpace(w.Title)
	w.StartsAt = w.StartsAt.UTC()
	w.EndsAt = w.EndsAt.UTC()
	seen := make(map[string]bool, len(w.MonitorIDs))
	ids := make([]string, 0, len(w.MonitorIDs))
	for _, id := range w.MonitorIDs {
		id = strings.ToLower(id)
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	w.MonitorIDs = ids
}

// Validate checks a normalized window being created or changed at now. The
// message is meant for the client. A window may already have started, so
// maintenance can be declared from now on, but it may not have ended.
func (w MaintenanceWindow) Validate(now time.Time) string {
	switch {
	case w.Title == "" || utf8.RuneCountInString(w.Title) > MaxMaintenanceTitleLength:
		return "title must be 1 to 100 characters"
	case w.StartsAt.IsZero() || w.EndsAt.IsZero():
		return "starts_at and ends_at are required"
	case !w.StartsAt.Before(w.EndsAt):
		return "starts_at must be before ends_at"
	case w.EndsAt.Sub(w.StartsAt) > MaxMaintenanceDuration:
		return "a maintenance window is at most 7 days long"
	case w.EndsAt.Before(now):
		return "ends_at must not be in the past"
	case len(w.MonitorIDs) == 0 || len(w.MonitorIDs) > MaxMaintenanceMonitors:
		return "monitor_ids must name 1 to 1000 monitors"
	}
	return ""
}

// MaintenanceFilter selects windows; empty fields match everything. State
// is judged at Now.
type MaintenanceFilter struct {
	State     MaintenanceState
	MonitorID string
	Now       time.Time
	Limit     int
	Offset    int
}

// MaintenanceRepository stores maintenance windows. Create and Update return
// ErrUnknownMonitor when a monitor ID does not exist; GetByID, Update and
// Delete return ErrNotFound for an unknown window.
type MaintenanceRepository interface {
	Create(ctx context.Context, window *MaintenanceWindow) error
	List(ctx context.Context, filter MaintenanceFilter) ([]MaintenanceWindow, error)
	GetByID(ctx context.Context, id string) (*MaintenanceWindow, error)
	Update(ctx context.Context, window *MaintenanceWindow) error
	Delete(ctx context.Context, id string) error
}
