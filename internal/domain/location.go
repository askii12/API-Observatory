package domain

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// Multi-location checks (ADR-0011).
const (
	// DefaultLocation is a worker's location when WORKER_LOCATION is not
	// set; checks recorded before locations existed belong to it.
	DefaultLocation = "default"
	// LocationActiveWindow is how recently one of a location's workers must
	// have polled for the location to be active.
	LocationActiveWindow = 2 * time.Minute
	// LocationExpiry is how long a location may be inactive before its
	// schedules are deleted.
	LocationExpiry = 24 * time.Hour
)

var locationPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,30}[a-z0-9])?$`)

// ValidLocation reports whether name is a usable location: 1 to 32
// lower-case letters, digits and inner hyphens, such as eu-west.
func ValidLocation(name string) bool {
	return locationPattern.MatchString(name)
}

// MajorityDown reports whether more than half of the active locations are
// down: the condition for an open down incident. With one location it is
// that location's state.
func MajorityDown(down, active int) bool {
	return active > 0 && down*2 > active
}

// EvaluateLocations decides the monitor's down incident from its
// locations' states after a probe result.
func EvaluateLocations(incidentOpen bool, down, active int) IncidentTransition {
	majority := MajorityDown(down, active)
	switch {
	case majority && !incidentOpen:
		return IncidentOpened
	case !majority && incidentOpen:
		return IncidentResolved
	default:
		return IncidentUnchanged
	}
}

// DescribeDown is the last_error of a down incident: the probe's error,
// prefixed with the failing locations when there is more than one active
// location, as in "down in eu-west, us-east (2 of 3): connection refused".
func DescribeDown(downLocations []string, active int, probeError *string) *string {
	if active <= 1 {
		return probeError
	}
	description := fmt.Sprintf("down in %s (%d of %d)", strings.Join(downLocations, ", "), len(downLocations), active)
	if probeError != nil && *probeError != "" {
		description += ": " + *probeError
	}
	return &description
}

// LocationState is a monitor's latest state in one active location.
type LocationState struct {
	Location string `json:"location"`
	// Down is true while the location has reached the monitor's failure
	// threshold and not yet its recovery threshold.
	Down bool `json:"down"`
	// LastCheck is the location's latest probe result; nil before its first.
	LastCheck *LocationCheck `json:"last_check"`
}

// LocationCheck summarises a probe result for LocationState.
type LocationCheck struct {
	Status    ProbeStatus `json:"status"`
	LatencyMs int64       `json:"latency_ms"`
	CheckedAt time.Time   `json:"checked_at"`
}

// LocationRepository reads monitors' per-location state.
type LocationRepository interface {
	// ListLocations returns the monitor's state in each active location,
	// sorted by name; ErrNotFound if the monitor does not exist.
	ListLocations(ctx context.Context, monitorID string) ([]LocationState, error)
}
