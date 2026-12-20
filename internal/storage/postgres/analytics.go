package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/askii12/api-observatory/internal/domain"
)

type AnalyticsRepository struct {
	db *sql.DB
}

func NewAnalyticsRepository(db *sql.DB) *AnalyticsRepository {
	return &AnalyticsRepository{db: db}
}

func (r *AnalyticsRepository) GetMonitorMetrics(
	ctx context.Context,
	monitorID string,
	from time.Time,
	to time.Time,
) (*domain.MonitorMetrics, error) {
	if !from.Before(to) {
		return nil, fmt.Errorf("from must be before to")
	}

	// The check counts and the success rate leave out checks made in
	// maintenance (ADR-0016); the latency figures include them.
	const query = `
		SELECT
			COUNT(*) FILTER (WHERE NOT maintenance),

			COUNT(*) FILTER (
				WHERE status = 'success' AND NOT maintenance
			),

			COUNT(*) FILTER (
				WHERE status = 'failure' AND NOT maintenance
			),

			CASE
				WHEN COUNT(*) FILTER (WHERE NOT maintenance) = 0 THEN NULL
				ELSE (
					COUNT(*) FILTER (WHERE status = 'success' AND NOT maintenance)
					* 100.0 / COUNT(*) FILTER (WHERE NOT maintenance)
				)::DOUBLE PRECISION
			END,

			COUNT(*) FILTER (
				WHERE status = 'success'
			),

			(AVG(latency_ms) FILTER (
				WHERE status = 'success'
			))::DOUBLE PRECISION,

			MIN(latency_ms) FILTER (
				WHERE status = 'success'
			),

			MAX(latency_ms) FILTER (
				WHERE status = 'success'
			),

			percentile_cont(0.50) WITHIN GROUP (
				ORDER BY latency_ms
			) FILTER (WHERE status = 'success'),

			percentile_cont(0.95) WITHIN GROUP (
				ORDER BY latency_ms
			) FILTER (WHERE status = 'success'),

			percentile_cont(0.99) WITHIN GROUP (
				ORDER BY latency_ms
			) FILTER (WHERE status = 'success')

		FROM probe_results
		WHERE monitor_id = $1
			AND checked_at >= $2
			AND checked_at < $3
	`

	var metrics domain.MonitorMetrics
	var successRate sql.NullFloat64

	var sampleCount int64
	var averageMs sql.NullFloat64
	var minMs sql.NullInt64
	var maxMs sql.NullInt64
	var p50Ms sql.NullFloat64
	var p95Ms sql.NullFloat64
	var p99Ms sql.NullFloat64

	err := r.db.QueryRowContext(
		ctx,
		query,
		monitorID,
		from,
		to,
	).Scan(
		&metrics.TotalChecks,
		&metrics.SuccessChecks,
		&metrics.FailedChecks,
		&successRate,
		&sampleCount,
		&averageMs,
		&minMs,
		&maxMs,
		&p50Ms,
		&p95Ms,
		&p99Ms,
	)
	if err != nil {
		return nil, fmt.Errorf("get monitor metrics: %w", err)
	}

	metrics.MonitorID = monitorID
	metrics.From = from
	metrics.To = to

	if successRate.Valid {
		metrics.SuccessRate = &successRate.Float64
	}

	if sampleCount > 0 {
		metrics.Latency = &domain.LatencyMetrics{
			SampleCount: sampleCount,
			AverageMs:   averageMs.Float64,
			MinMs:       minMs.Int64,
			MaxMs:       maxMs.Int64,
			P50Ms:       p50Ms.Float64,
			P95Ms:       p95Ms.Float64,
			P99Ms:       p99Ms.Float64,
		}
	}

	return &metrics, nil
}

func (r *AnalyticsRepository) GetAvailabilityTimeline(
	ctx context.Context,
	monitorID string,
	from time.Time,
	to time.Time,
	bucketSize time.Duration,
) ([]domain.AvailabilityBucket, error) {
	if !from.Before(to) {
		return nil, fmt.Errorf("from must be before to")
	}

	if bucketSize <= 0 {
		return nil, fmt.Errorf("bucket size must be positive")
	}

	const query = `
		WITH buckets AS (
			SELECT bucket_start
			FROM generate_series(
				$2::timestamptz,
				$3::timestamptz,
				make_interval(secs => $4::double precision)
			) AS series(bucket_start)
			WHERE bucket_start < $3
		),
		aggregated AS (
			SELECT
				date_bin(
					make_interval(secs => $4::double precision),
					checked_at,
					$2::timestamptz
				) AS bucket_start,

				COUNT(*) AS total_checks,

				COUNT(*) FILTER (
					WHERE status = 'success'
				) AS success_checks,

				COUNT(*) FILTER (
					WHERE status = 'failure'
				) AS failed_checks

			FROM probe_results
			WHERE monitor_id = $1
				AND checked_at >= $2
				AND checked_at < $3
				-- Maintenance checks are left out (ADR-0016).
				AND NOT maintenance
			GROUP BY bucket_start
		)
		SELECT
			b.bucket_start,
			LEAST(
				b.bucket_start + make_interval(secs => $4::double precision),
				$3::timestamptz
			) AS bucket_end,
			COALESCE(a.total_checks, 0),
			COALESCE(a.success_checks, 0),
			COALESCE(a.failed_checks, 0),

			CASE
				WHEN a.total_checks IS NULL THEN NULL
				ELSE (
					a.success_checks * 100.0 / a.total_checks
				)::DOUBLE PRECISION
			END

		FROM buckets b
		LEFT JOIN aggregated a
			ON a.bucket_start = b.bucket_start
		ORDER BY b.bucket_start
	`

	rows, err := r.db.QueryContext(
		ctx,
		query,
		monitorID,
		from,
		to,
		bucketSize.Seconds(),
	)
	if err != nil {
		return nil, fmt.Errorf("get availability timeline: %w", err)
	}
	defer rows.Close()

	buckets := make([]domain.AvailabilityBucket, 0)

	for rows.Next() {
		var bucket domain.AvailabilityBucket
		var availabilityRate sql.NullFloat64

		if err := rows.Scan(
			&bucket.From,
			&bucket.To,
			&bucket.TotalChecks,
			&bucket.SuccessChecks,
			&bucket.FailedChecks,
			&availabilityRate,
		); err != nil {
			return nil, fmt.Errorf("scan availability bucket: %w", err)
		}

		if availabilityRate.Valid {
			bucket.AvailabilityRate = &availabilityRate.Float64
		}

		buckets = append(buckets, bucket)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate availability buckets: %w", err)
	}

	return buckets, nil
}

func (r *AnalyticsRepository) GetLatencyTimeline(
	ctx context.Context,
	monitorID string,
	from time.Time,
	to time.Time,
	bucketSize time.Duration,
) ([]domain.LatencyBucket, error) {
	if !from.Before(to) {
		return nil, fmt.Errorf("from must be before to")
	}

	if bucketSize <= 0 {
		return nil, fmt.Errorf("bucket size must be positive")
	}

	const query = `
		WITH buckets AS (
			SELECT bucket_start
			FROM generate_series(
				$2::timestamptz,
				$3::timestamptz,
				make_interval(secs => $4::double precision)
			) AS series(bucket_start)
			WHERE bucket_start < $3
		),
		aggregated AS (
			SELECT
				date_bin(
					make_interval(secs => $4::double precision),
					checked_at,
					$2::timestamptz
				) AS bucket_start,

				COUNT(*) AS sample_count,

				AVG(latency_ms)::DOUBLE PRECISION AS average_ms,
				MIN(latency_ms) AS min_ms,
				MAX(latency_ms) AS max_ms,

				percentile_cont(0.50) WITHIN GROUP (
					ORDER BY latency_ms
				) AS p50_ms,

				percentile_cont(0.95) WITHIN GROUP (
					ORDER BY latency_ms
				) AS p95_ms,

				percentile_cont(0.99) WITHIN GROUP (
					ORDER BY latency_ms
				) AS p99_ms

			FROM probe_results
			WHERE monitor_id = $1
				AND checked_at >= $2
				AND checked_at < $3
				AND status = 'success'
			GROUP BY bucket_start
		)
		SELECT
			b.bucket_start,

			LEAST(
				b.bucket_start + make_interval(secs => $4::double precision),
				$3::timestamptz
			) AS bucket_end,

			COALESCE(a.sample_count, 0),
			a.average_ms,
			a.min_ms,
			a.max_ms,
			a.p50_ms,
			a.p95_ms,
			a.p99_ms

		FROM buckets b
		LEFT JOIN aggregated a
			ON a.bucket_start = b.bucket_start
		ORDER BY b.bucket_start
	`

	rows, err := r.db.QueryContext(
		ctx,
		query,
		monitorID,
		from,
		to,
		bucketSize.Seconds(),
	)
	if err != nil {
		return nil, fmt.Errorf("get latency timeline: %w", err)
	}
	defer rows.Close()

	buckets := make([]domain.LatencyBucket, 0)

	for rows.Next() {
		var bucket domain.LatencyBucket

		var sampleCount int64
		var averageMs sql.NullFloat64
		var minMs sql.NullInt64
		var maxMs sql.NullInt64
		var p50Ms sql.NullFloat64
		var p95Ms sql.NullFloat64
		var p99Ms sql.NullFloat64

		if err := rows.Scan(
			&bucket.From,
			&bucket.To,
			&sampleCount,
			&averageMs,
			&minMs,
			&maxMs,
			&p50Ms,
			&p95Ms,
			&p99Ms,
		); err != nil {
			return nil, fmt.Errorf("scan latency bucket: %w", err)
		}

		bucket.SampleCount = sampleCount

		if sampleCount > 0 {
			bucket.AverageMs = averageMs.Float64
			bucket.MinMs = minMs.Int64
			bucket.MaxMs = maxMs.Int64
			bucket.P50Ms = p50Ms.Float64
			bucket.P95Ms = p95Ms.Float64
			bucket.P99Ms = p99Ms.Float64
		}

		buckets = append(buckets, bucket)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate latency buckets: %w", err)
	}

	return buckets, nil
}

var _ domain.AnalyticsRepository = (*AnalyticsRepository)(nil)
