package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/askii12/api-observatory/internal/domain"
)

// BaselinesComputedAt returns when latency baselines were last computed;
// ok is false if there are none.
func (s *RuleStore) BaselinesComputedAt(ctx context.Context) (at time.Time, ok bool, err error) {
	var latest sql.NullTime
	if err := s.db.QueryRowContext(ctx, `SELECT MAX(computed_at) FROM latency_baselines`).Scan(&latest); err != nil {
		return time.Time{}, false, fmt.Errorf("read baseline age: %w", err)
	}
	return latest.Time, latest.Valid, nil
}

// RefreshLatencyBaselines recomputes the latency baseline of every enabled
// monitor with alerts from its successful checks between
// domain.BaselineWindow and domain.BaselineGap before now (ADR-0010), and
// deletes the baselines of monitors that no longer qualify. It returns how
// many baselines it stored.
func (s *RuleStore) RefreshLatencyBaselines(ctx context.Context, now time.Time) (int, error) {
	var stored int
	err := s.db.QueryRowContext(ctx, `
		WITH samples AS (
			SELECT r.monitor_id, r.latency_ms
			FROM probe_results AS r
			JOIN monitors AS m ON m.id = r.monitor_id
			WHERE m.enabled AND m.alerts_enabled
			  AND r.status = 'success'
			  AND NOT r.maintenance
			  AND r.checked_at >= $1::timestamptz - make_interval(secs => $2)
			  AND r.checked_at < $1::timestamptz - make_interval(secs => $3)
		),
		medians AS (
			SELECT monitor_id, COUNT(*) AS samples,
				percentile_cont(0.5) WITHIN GROUP (ORDER BY latency_ms) AS median
			FROM samples
			GROUP BY monitor_id
			HAVING COUNT(*) >= $4
		),
		deviations AS (
			SELECT s.monitor_id,
				percentile_cont(0.5) WITHIN GROUP (ORDER BY abs(s.latency_ms - m.median)) AS mad
			FROM samples AS s
			JOIN medians AS m USING (monitor_id)
			GROUP BY s.monitor_id
		),
		stored AS (
			INSERT INTO latency_baselines (monitor_id, median_ms, mad_ms, sample_count, computed_at)
			SELECT m.monitor_id, m.median, d.mad, m.samples, $1
			FROM medians AS m
			JOIN deviations AS d USING (monitor_id)
			ON CONFLICT (monitor_id) DO UPDATE SET
				median_ms = EXCLUDED.median_ms,
				mad_ms = EXCLUDED.mad_ms,
				sample_count = EXCLUDED.sample_count,
				computed_at = EXCLUDED.computed_at
			RETURNING monitor_id
		),
		dropped AS (
			DELETE FROM latency_baselines
			WHERE monitor_id NOT IN (SELECT monitor_id FROM stored)
		)
		SELECT COUNT(*) FROM stored
	`, now, domain.BaselineWindow.Seconds(), domain.BaselineGap.Seconds(), domain.MinBaselineSamples).Scan(&stored)
	if err != nil {
		return 0, fmt.Errorf("refresh latency baselines: %w", err)
	}
	return stored, nil
}

// ListAnomalyCandidates returns the monitors to check for a latency anomaly
// at now: enabled monitors with alerts and a baseline, and monitors with an
// open anomaly incident, with the median of their recent successful checks.
func (s *RuleStore) ListAnomalyCandidates(ctx context.Context, now time.Time) ([]domain.AnomalyCandidate, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT m.id, m.enabled, m.alerts_enabled, m.interval_seconds,
			b.median_ms, b.mad_ms, b.sample_count, b.computed_at,
			recent.median, recent.samples,
			EXISTS (
				SELECT 1 FROM incidents AS i
				WHERE i.monitor_id = m.id AND i.kind = 'latency_anomaly' AND i.resolved_at IS NULL
			)
		FROM monitors AS m
		LEFT JOIN latency_baselines AS b ON b.monitor_id = m.id
		-- The recent window: domain.AnomalyWindowFor.
		CROSS JOIN LATERAL (
			SELECT COUNT(*) AS samples,
				percentile_cont(0.5) WITHIN GROUP (ORDER BY r.latency_ms) AS median
			FROM probe_results AS r
			WHERE r.monitor_id = m.id
			  AND r.status = 'success'
			  AND NOT r.maintenance
			  AND r.checked_at >= $1::timestamptz - make_interval(secs => LEAST($3, GREATEST($2, $4 * m.interval_seconds)))
			  AND r.checked_at < $1::timestamptz
		) AS recent
		WHERE (m.enabled AND m.alerts_enabled AND b.monitor_id IS NOT NULL)
		   OR EXISTS (
				SELECT 1 FROM incidents AS i
				WHERE i.monitor_id = m.id AND i.kind = 'latency_anomaly' AND i.resolved_at IS NULL
		   )
	`, now, domain.AnomalyWindow.Seconds(), domain.MaxAnomalyWindow.Seconds(), domain.AnomalyWindowChecks)
	if err != nil {
		return nil, fmt.Errorf("list anomaly candidates: %w", err)
	}
	defer rows.Close()

	candidates := make([]domain.AnomalyCandidate, 0)
	for rows.Next() {
		var c domain.AnomalyCandidate
		var median, mad, recentMedian sql.NullFloat64
		var samples sql.NullInt64
		var computedAt sql.NullTime
		if err := rows.Scan(&c.MonitorID, &c.Enabled, &c.AlertsEnabled, &c.IntervalSeconds,
			&median, &mad, &samples, &computedAt, &recentMedian, &c.RecentCount, &c.Open); err != nil {
			return nil, fmt.Errorf("scan anomaly candidate: %w", err)
		}
		if median.Valid {
			c.Baseline = &domain.LatencyBaseline{MedianMs: median.Float64, MADMs: mad.Float64, SampleCount: samples.Int64, ComputedAt: computedAt.Time}
		}
		if recentMedian.Valid {
			c.RecentMedianMs = &recentMedian.Float64
		}
		candidates = append(candidates, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate anomaly candidates: %w", err)
	}
	return candidates, nil
}
