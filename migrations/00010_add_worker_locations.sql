-- Multi-location checks (ADR-0011): workers declare a location, every
-- monitor has a schedule and alert counters per location, and probe results
-- record where they came from.

-- One row per location, upserted by its workers on every poll. A location
-- is active while last_seen_at is recent.
CREATE TABLE worker_locations (
    location TEXT PRIMARY KEY,
    last_seen_at TIMESTAMPTZ NOT NULL
);

CREATE TABLE monitor_locations (
    monitor_id UUID NOT NULL
        REFERENCES monitors (id) ON DELETE CASCADE,
    location TEXT NOT NULL,

    next_run_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    lease_owner TEXT,
    lease_expires_at TIMESTAMPTZ,

    -- The down rule's counters (ADR-0004), now per location; one of them
    -- is always 0.
    consecutive_failures INTEGER NOT NULL DEFAULT 0
        CHECK (consecutive_failures >= 0),
    consecutive_successes INTEGER NOT NULL DEFAULT 0
        CHECK (consecutive_successes >= 0),
    -- Reached the failure threshold and not yet the recovery threshold.
    down BOOLEAN NOT NULL DEFAULT FALSE,

    PRIMARY KEY (monitor_id, location)
);

-- Serves the claim of one location's due rows.
CREATE INDEX idx_monitor_locations_due
    ON monitor_locations (location, next_run_at);

-- Existing schedules and counters become the 'default' location's. A monitor
-- with an open down incident is down there, so the incident resolves as
-- before.
INSERT INTO monitor_locations (
    monitor_id, location, next_run_at, lease_owner, lease_expires_at,
    consecutive_failures, consecutive_successes, down
)
SELECT
    m.id, 'default', m.next_run_at, m.lease_owner, m.lease_expires_at,
    m.consecutive_failures, m.consecutive_successes,
    EXISTS (
        SELECT 1 FROM incidents i
        WHERE i.monitor_id = m.id AND i.kind = 'down' AND i.resolved_at IS NULL
    )
FROM monitors m;

-- The default location counts as seen now, so its schedules are neither
-- ignored nor pruned before its workers' first heartbeat.
INSERT INTO worker_locations (location, last_seen_at) VALUES ('default', NOW());

DROP INDEX idx_monitors_due;

ALTER TABLE monitors
    DROP COLUMN next_run_at,
    DROP COLUMN lease_owner,
    DROP COLUMN lease_expires_at,
    DROP COLUMN consecutive_failures,
    DROP COLUMN consecutive_successes;

ALTER TABLE probe_results
    ADD COLUMN location TEXT NOT NULL DEFAULT 'default';
