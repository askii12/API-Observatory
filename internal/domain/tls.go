package domain

import (
	"fmt"
	"time"
)

// TLS certificate expiry (ADR-0017).

// TLSExpiryLookback is how far back the rule loop looks for each location's
// latest certificate expiry.
const TLSExpiryLookback = 24 * time.Hour

// TLSCandidate is a monitor the rule loop checks for an expiring
// certificate: one with alerts and a threshold, or one with an open
// tls_expiry incident.
type TLSCandidate struct {
	MonitorID     string
	Enabled       bool
	AlertsEnabled bool
	ExpiryDays    int
	// ExpiresAt is the earliest, across locations, of each location's
	// latest certificate expiry within TLSExpiryLookback; nil without any.
	ExpiresAt *time.Time
	Open      bool
}

// EvaluateTLSExpiry decides whether a monitor's tls_expiry incident opens or
// resolves at now; nil when nothing changes. It opens when the certificate
// expires within ExpiryDays. It resolves when a certificate is seen beyond
// the threshold, or the monitor stops qualifying (paused, alerts off,
// threshold 0). Without a recent expiry an open incident stays: the
// certificate may have expired, and then the checks fail.
func EvaluateTLSExpiry(c TLSCandidate, now time.Time) *RuleDecision {
	qualifies := c.Enabled && c.AlertsEnabled && c.ExpiryDays > 0
	if !qualifies {
		if c.Open {
			return &RuleDecision{MonitorID: c.MonitorID, Kind: IncidentKindTLSExpiry, Transition: IncidentResolved}
		}
		return nil
	}
	if c.ExpiresAt == nil {
		return nil
	}

	expiring := !c.ExpiresAt.After(now.Add(time.Duration(c.ExpiryDays) * 24 * time.Hour))
	switch {
	case expiring && !c.Open:
		return &RuleDecision{
			MonitorID:    c.MonitorID,
			Kind:         IncidentKindTLSExpiry,
			Transition:   IncidentOpened,
			FailureCount: 1,
			Description:  DescribeTLSExpiry(*c.ExpiresAt, now),
		}
	case !expiring && c.Open:
		return &RuleDecision{MonitorID: c.MonitorID, Kind: IncidentKindTLSExpiry, Transition: IncidentResolved}
	}
	return nil
}

// DescribeTLSExpiry says when a certificate expires, for example
// "certificate expires 2027-01-02 (in 9 days)".
func DescribeTLSExpiry(expiresAt, now time.Time) string {
	date := expiresAt.UTC().Format(DateLayout)
	left := expiresAt.Sub(now)
	switch {
	case left <= 0:
		return fmt.Sprintf("certificate expired %s", date)
	case left < 24*time.Hour:
		return fmt.Sprintf("certificate expires %s (in less than a day)", date)
	}
	days := int(left / (24 * time.Hour))
	unit := "days"
	if days == 1 {
		unit = "day"
	}
	return fmt.Sprintf("certificate expires %s (in %d %s)", date, days, unit)
}
