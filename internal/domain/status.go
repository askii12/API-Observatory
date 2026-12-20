package domain

import (
	"context"
	"slices"
	"strings"
	"time"
)

// Public status page (ADR-0013).

const (
	// StatusHistoryDays is how many UTC days the status page shows, today
	// included.
	StatusHistoryDays = 90
	// StatusIncidentWindow is how long resolved incidents stay listed.
	StatusIncidentWindow = 14 * 24 * time.Hour
	// DailyChecksRefreshInterval is how often the rule loop recomputes
	// yesterday's and today's daily check counts.
	DailyChecksRefreshInterval = 10 * time.Minute
	// DailyChecksExpiry is how long daily check counts are kept.
	DailyChecksExpiry = StatusHistoryDays * 24 * time.Hour
)

// Overall states of the status page.
const (
	StatusOperational   = "operational"
	StatusPartialOutage = "partial_outage"
	StatusMajorOutage   = "major_outage"
)

// States of a monitor on the status page.
const (
	MonitorStatusOperational = "operational"
	MonitorStatusDown        = "down"
	MonitorStatusPaused      = "paused"
	// MonitorStatusMaintenance: one of the monitor's maintenance windows is
	// active (ADR-0016).
	MonitorStatusMaintenance = "maintenance"
)

// StatusPage is everything the public status page shows. It holds no IDs,
// URLs, error messages or locations.
type StatusPage struct {
	Status    string           `json:"status"`
	UpdatedAt time.Time        `json:"updated_at"`
	Monitors  []StatusMonitor  `json:"monitors"`
	Incidents []StatusIncident `json:"incidents"`
	// Maintenance lists the active windows and those starting within
	// StatusMaintenanceHorizon that cover a public monitor, soonest first
	// (ADR-0016).
	Maintenance []StatusMaintenance `json:"maintenance"`
}

type StatusMaintenance struct {
	Title    string    `json:"title"`
	StartsAt time.Time `json:"starts_at"`
	EndsAt   time.Time `json:"ends_at"`
	// Monitors are the public names of the public monitors it covers.
	Monitors []string `json:"monitors"`
}

type StatusMonitor struct {
	Name string `json:"name"`
	// Group is the monitor's status page group, or nil (ADR-0022).
	Group  *string `json:"group"`
	Status string  `json:"status"`
	// Uptime is successful checks over all checks in Days; nil without
	// checks.
	Uptime *float64 `json:"uptime"`
	// Days are StatusHistoryDays entries, oldest first, ending today.
	Days []StatusDay `json:"days"`
}

type StatusDay struct {
	// Date is the UTC day, YYYY-MM-DD.
	Date         string   `json:"date"`
	Checks       int      `json:"checks"`
	Failures     int      `json:"failures"`
	Availability *float64 `json:"availability"`
}

type StatusIncident struct {
	Monitor    string     `json:"monitor"`
	OpenedAt   time.Time  `json:"opened_at"`
	ResolvedAt *time.Time `json:"resolved_at"`
}

// PublicMonitor is a public monitor as the status page reads it.
type PublicMonitor struct {
	ID      string
	Name    string
	Group   *string
	Enabled bool
	Down    bool
	// Maintenance: one of its maintenance windows is active.
	Maintenance bool
	Counts      map[string]DayCounts // by date
}

type DayCounts struct {
	Checks, Failures int
}

// PublicIncident is a down incident of a public monitor.
type PublicIncident struct {
	MonitorID  string
	OpenedAt   time.Time
	ResolvedAt *time.Time
}

// PublicMaintenance is a maintenance window as the status page reads it:
// MonitorIDs are only its public monitors.
type PublicMaintenance struct {
	Title      string
	StartsAt   time.Time
	EndsAt     time.Time
	MonitorIDs []string
}

// StatusRepository reads what the status page shows.
type StatusRepository interface {
	// PublicMonitors returns the public monitors with their daily counts
	// from `from` on, today counted from the probe results.
	PublicMonitors(ctx context.Context, from, now time.Time) ([]PublicMonitor, error)
	// PublicIncidents returns down incidents of public monitors, open or
	// resolved since `since`, newest first.
	PublicIncidents(ctx context.Context, since time.Time) ([]PublicIncident, error)
	// PublicMaintenance returns the windows that cover a public monitor and
	// are active at now or start before until, soonest first.
	PublicMaintenance(ctx context.Context, now, until time.Time) ([]PublicMaintenance, error)
}

// DateLayout formats a StatusDay date.
const DateLayout = "2006-01-02"

// BuildStatusPage assembles the page from the public monitors (with their
// display names), their down incidents and their maintenance windows.
// Monitors in maintenance do not count towards the overall status.
// Monitors are ordered by group, ungrouped last, then by name (ADR-0022).
func BuildStatusPage(monitors []PublicMonitor, incidents []PublicIncident, maintenance []PublicMaintenance, now time.Time) StatusPage {
	now = now.UTC()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	page := StatusPage{
		Status:      StatusOperational,
		UpdatedAt:   now,
		Monitors:    make([]StatusMonitor, 0, len(monitors)),
		Incidents:   make([]StatusIncident, 0, len(incidents)),
		Maintenance: make([]StatusMaintenance, 0, len(maintenance)),
	}

	names := make(map[string]string, len(monitors))
	active, down := 0, 0
	for _, m := range monitors {
		names[m.ID] = m.Name
		sm := StatusMonitor{Name: m.Name, Group: m.Group, Status: MonitorStatusOperational, Days: make([]StatusDay, 0, StatusHistoryDays)}
		switch {
		case !m.Enabled:
			sm.Status = MonitorStatusPaused
		case m.Maintenance:
			sm.Status = MonitorStatusMaintenance
		case m.Down:
			sm.Status = MonitorStatusDown
		}
		if m.Enabled && !m.Maintenance {
			active++
			if m.Down {
				down++
			}
		}

		var checks, failures int
		for i := StatusHistoryDays - 1; i >= 0; i-- {
			date := today.AddDate(0, 0, -i).Format(DateLayout)
			c := m.Counts[date]
			sm.Days = append(sm.Days, StatusDay{Date: date, Checks: c.Checks, Failures: c.Failures, Availability: availability(c)})
			checks += c.Checks
			failures += c.Failures
		}
		sm.Uptime = availability(DayCounts{Checks: checks, Failures: failures})
		page.Monitors = append(page.Monitors, sm)
	}

	switch {
	case down > 0 && down == active:
		page.Status = StatusMajorOutage
	case down > 0:
		page.Status = StatusPartialOutage
	}

	for _, in := range incidents {
		name, ok := names[in.MonitorID]
		if !ok {
			continue
		}
		page.Incidents = append(page.Incidents, StatusIncident{Monitor: name, OpenedAt: in.OpenedAt, ResolvedAt: in.ResolvedAt})
	}

	for _, w := range maintenance {
		covered := make([]string, 0, len(w.MonitorIDs))
		for _, id := range w.MonitorIDs {
			if name, ok := names[id]; ok {
				covered = append(covered, name)
			}
		}
		// A monitor made public or private between the queries may leave
		// a window with none.
		if len(covered) == 0 {
			continue
		}
		slices.Sort(covered)
		page.Maintenance = append(page.Maintenance, StatusMaintenance{
			Title: w.Title, StartsAt: w.StartsAt, EndsAt: w.EndsAt, Monitors: covered,
		})
	}
	slices.SortStableFunc(page.Monitors, compareStatusMonitors)

	return page
}

// compareStatusMonitors orders grouped monitors before ungrouped ones, by
// group and then by name, case-insensitively with exact order to break ties.
func compareStatusMonitors(a, b StatusMonitor) int {
	switch {
	case a.Group == nil && b.Group != nil:
		return 1
	case a.Group != nil && b.Group == nil:
		return -1
	case a.Group != nil:
		if c := compareFold(*a.Group, *b.Group); c != 0 {
			return c
		}
	}
	return compareFold(a.Name, b.Name)
}

func compareFold(a, b string) int {
	if c := strings.Compare(strings.ToLower(a), strings.ToLower(b)); c != 0 {
		return c
	}
	return strings.Compare(a, b)
}

func availability(c DayCounts) *float64 {
	if c.Checks == 0 {
		return nil
	}
	a := float64(c.Checks-c.Failures) / float64(c.Checks)
	return &a
}
