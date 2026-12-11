-- Latency anomalies (ADR-0010): per-monitor latency baselines and a new
-- incident kind.

ALTER TABLE incidents
    DROP CONSTRAINT incidents_kind_check,
    ADD CONSTRAINT incidents_kind_check
        CHECK (kind IN ('down', 'slo_burn_fast', 'slo_burn_slow', 'latency_anomaly'));

-- Recomputed hourly by the worker's rule loop from the past week of
-- successful checks; a monitor without enough checks has no row.
CREATE TABLE latency_baselines (
    monitor_id UUID PRIMARY KEY
        REFERENCES monitors (id) ON DELETE CASCADE,

    median_ms DOUBLE PRECISION NOT NULL CHECK (median_ms >= 0),
    -- Median absolute deviation from median_ms.
    mad_ms DOUBLE PRECISION NOT NULL CHECK (mad_ms >= 0),
    sample_count INTEGER NOT NULL CHECK (sample_count > 0),

    computed_at TIMESTAMPTZ NOT NULL
);
