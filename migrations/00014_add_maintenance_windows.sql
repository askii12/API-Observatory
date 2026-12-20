-- Maintenance windows (ADR-0016): while one covers a monitor, no incident
-- opens for it, and its checks are marked so that availability and the SLO
-- leave them out.

CREATE TABLE maintenance_windows (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),

    -- Shown on the public status page when the window covers a public
    -- monitor.
    title TEXT NOT NULL CHECK (char_length(title) BETWEEN 1 AND 100),

    starts_at TIMESTAMPTZ NOT NULL,
    ends_at TIMESTAMPTZ NOT NULL,

    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),

    CONSTRAINT maintenance_windows_period CHECK (
        starts_at < ends_at AND ends_at - starts_at <= INTERVAL '7 days'
    )
);

-- Listing by state and pruning go by the end.
CREATE INDEX idx_maintenance_windows_ends_at ON maintenance_windows (ends_at);

CREATE TABLE maintenance_window_monitors (
    window_id UUID NOT NULL REFERENCES maintenance_windows(id) ON DELETE CASCADE,
    monitor_id UUID NOT NULL REFERENCES monitors(id) ON DELETE CASCADE,
    PRIMARY KEY (window_id, monitor_id)
);

-- Recording a check looks up the monitor's windows.
CREATE INDEX idx_maintenance_window_monitors_monitor ON maintenance_window_monitors (monitor_id);

-- Set when the check is recorded, never recomputed. A constant default does
-- not rewrite the table.
ALTER TABLE probe_results
    ADD COLUMN maintenance BOOLEAN NOT NULL DEFAULT FALSE;
