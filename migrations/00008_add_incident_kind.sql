-- Burn-rate alerts (ADR-0009): incidents get a kind. Existing incidents are
-- all from the consecutive-failures rule, so they become 'down'.

ALTER TABLE incidents
    ADD COLUMN kind TEXT NOT NULL DEFAULT 'down'
        CHECK (kind IN ('down', 'slo_burn_fast', 'slo_burn_slow'));

-- At most one open incident per monitor and kind.
DROP INDEX idx_incidents_one_open_per_monitor;

CREATE UNIQUE INDEX idx_incidents_one_open_per_monitor_kind
    ON incidents (monitor_id, kind)
    WHERE resolved_at IS NULL;
