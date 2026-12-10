-- Alerting (ADR-0004): per-monitor rule settings, consecutive-result
-- counters, and incidents.

ALTER TABLE monitors
    ADD COLUMN alerts_enabled BOOLEAN NOT NULL DEFAULT TRUE,
    ADD COLUMN failure_threshold INTEGER NOT NULL DEFAULT 3
        CHECK (failure_threshold BETWEEN 1 AND 100),
    ADD COLUMN recovery_threshold INTEGER NOT NULL DEFAULT 1
        CHECK (recovery_threshold BETWEEN 1 AND 100),
    -- Maintained by the worker when it records a result; one of them is
    -- always 0. Existing monitors start from 0: past results are not replayed.
    ADD COLUMN consecutive_failures INTEGER NOT NULL DEFAULT 0
        CHECK (consecutive_failures >= 0),
    ADD COLUMN consecutive_successes INTEGER NOT NULL DEFAULT 0
        CHECK (consecutive_successes >= 0);

CREATE TABLE incidents (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),

    monitor_id UUID NOT NULL
        REFERENCES monitors(id)
        ON DELETE CASCADE,

    -- checked_at of the probe that opened or resolved the incident.
    opened_at TIMESTAMPTZ NOT NULL,
    resolved_at TIMESTAMPTZ,

    -- Consecutive failures when the incident opened.
    failure_count INTEGER NOT NULL CHECK (failure_count >= 1),

    -- Error of the latest failed probe while the incident was open.
    last_error TEXT,

    CHECK (resolved_at IS NULL OR resolved_at >= opened_at)
);

-- At most one open incident per monitor, enforced by the database even if
-- two transactions raced past the monitor row lock.
CREATE UNIQUE INDEX idx_incidents_one_open_per_monitor
    ON incidents (monitor_id)
    WHERE resolved_at IS NULL;

CREATE INDEX idx_incidents_monitor_opened
    ON incidents (monitor_id, opened_at DESC);

CREATE INDEX idx_incidents_opened
    ON incidents (opened_at DESC);
