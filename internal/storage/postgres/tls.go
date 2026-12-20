package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/askii12/api-observatory/internal/domain"
)

// ListTLSCandidates returns the monitors the rule loop checks for an
// expiring certificate (ADR-0017): those with alerts and a threshold, and
// those with an open tls_expiry incident. ExpiresAt is, per location, the
// latest check within domain.TLSExpiryLookback that recorded an expiry; the
// earliest of those across locations.
func (s *RuleStore) ListTLSCandidates(ctx context.Context, now time.Time) ([]domain.TLSCandidate, error) {
	rows, err := s.db.QueryContext(ctx, `
		WITH open AS (
			SELECT DISTINCT monitor_id FROM incidents
			WHERE kind = 'tls_expiry' AND resolved_at IS NULL
		)
		SELECT m.id, m.enabled, m.alerts_enabled, m.tls_expiry_days,
			(
				SELECT MIN(latest.tls_expires_at)
				FROM (
					SELECT DISTINCT ON (r.location) r.tls_expires_at
					FROM probe_results AS r
					WHERE r.monitor_id = m.id
					  AND r.tls_expires_at IS NOT NULL
					  AND r.checked_at >= $1::timestamptz - make_interval(secs => $2)
					  AND r.checked_at < $1::timestamptz
					ORDER BY r.location, r.checked_at DESC
				) AS latest
			),
			open.monitor_id IS NOT NULL
		FROM monitors AS m
		LEFT JOIN open ON open.monitor_id = m.id
		WHERE (m.enabled AND m.alerts_enabled AND m.tls_expiry_days > 0)
		   OR open.monitor_id IS NOT NULL
	`, now, domain.TLSExpiryLookback.Seconds())
	if err != nil {
		return nil, fmt.Errorf("list TLS candidates: %w", err)
	}
	defer rows.Close()

	candidates := make([]domain.TLSCandidate, 0)
	for rows.Next() {
		var c domain.TLSCandidate
		var expiresAt sql.NullTime
		if err := rows.Scan(&c.MonitorID, &c.Enabled, &c.AlertsEnabled, &c.ExpiryDays, &expiresAt, &c.Open); err != nil {
			return nil, fmt.Errorf("scan TLS candidate: %w", err)
		}
		if expiresAt.Valid {
			at := expiresAt.Time.UTC()
			c.ExpiresAt = &at
		}
		candidates = append(candidates, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate TLS candidates: %w", err)
	}
	return candidates, nil
}
