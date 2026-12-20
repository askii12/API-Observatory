package notify

import (
	"fmt"
	"strings"
	"time"

	"github.com/askii12/api-observatory/internal/domain"
)

// maxMessageErrorLength bounds the error quoted in Slack and email messages.
const maxMessageErrorLength = 500

// kindTitles names an opened incident, by kind, in message titles.
var kindTitles = map[domain.IncidentKind]string{
	domain.IncidentKindDown:           "Down",
	domain.IncidentKindSLOBurnFast:    "SLO budget burning fast",
	domain.IncidentKindSLOBurnSlow:    "SLO budget burning",
	domain.IncidentKindLatencyAnomaly: "Latency anomaly",
	domain.IncidentKindTLSExpiry:      "TLS certificate expiry",
}

// message is the human-readable form of a notification shared by Slack and
// email (ADR-0014): what the webhook payload carries, never the monitor
// URL. Its fields are plain, unescaped text; each sender escapes them.
type message struct {
	// Title is "Down", "Resolved", ... ; Monitor the monitor's name.
	Title, Monitor string
	// Lines are the details, one fact each.
	Lines []string
	// Error is the incident's last error, truncated; empty without one.
	Error string
	// Link is the monitor's dashboard page; empty without DASHBOARD_URL.
	Link string
}

// Summary is the one-line form: "Down: Payments API".
func (m message) Summary() string {
	if m.Monitor == "" {
		return m.Title
	}
	return m.Title + ": " + m.Monitor
}

func newMessage(d domain.NotificationDelivery, dashboardURL string) message {
	if d.Event == domain.NotificationEventTest {
		return message{
			Title: "Test notification",
			Lines: []string{"This channel is set up: API Observatory will send incidents here."},
			Link:  strings.TrimRight(dashboardURL, "/"),
		}
	}

	in := d.Incident
	kind, ok := kindTitles[in.Kind]
	switch {
	case !ok && in.Kind != "":
		kind = string(in.Kind)
	case !ok:
		kind = "Incident"
	}
	m := message{Title: kind, Monitor: d.MonitorName}
	if d.Event == domain.NotificationEventResolved {
		m.Title = "Resolved"
		m.Lines = append(m.Lines, "Incident: "+kind+".")
	}
	if d.Event == domain.NotificationEventReminder {
		// Only down incidents remind (ADR-0023).
		m.Title = "Still " + strings.ToLower(kind)
		m.Lines = append(m.Lines, fmt.Sprintf("Open for %s, not acknowledged (reminder %d).", formatDuration(d.QueuedAt.Sub(in.OpenedAt)), d.Sequence))
	}
	m.Lines = append(m.Lines, "Opened: "+formatTime(in.OpenedAt)+".")
	if in.ResolvedAt != nil {
		m.Lines = append(m.Lines, fmt.Sprintf("Resolved: %s, after %s.", formatTime(*in.ResolvedAt), in.ResolvedAt.Sub(in.OpenedAt).Round(time.Second)))
	}
	if in.Kind == domain.IncidentKindDown {
		m.Lines = append(m.Lines, fmt.Sprintf("Failed checks in a row: %d.", in.FailureCount))
	}
	if in.LastError != nil {
		m.Error = truncate(oneLine(*in.LastError), maxMessageErrorLength)
	}
	if dashboardURL != "" && in.MonitorID != "" {
		m.Link = strings.TrimRight(dashboardURL, "/") + "/monitors/" + in.MonitorID
	}
	return m
}

// formatDuration writes a duration in hours and minutes: "1 h 15 min",
// "45 min".
func formatDuration(d time.Duration) string {
	minutes := int(d.Round(time.Minute) / time.Minute)
	switch {
	case minutes < 60:
		return fmt.Sprintf("%d min", minutes)
	case minutes%60 == 0:
		return fmt.Sprintf("%d h", minutes/60)
	}
	return fmt.Sprintf("%d h %d min", minutes/60, minutes%60)
}

func formatTime(t time.Time) string {
	return t.UTC().Format("2006-01-02 15:04:05 UTC")
}

// oneLine replaces line breaks and other control characters with spaces.
func oneLine(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, s)
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
