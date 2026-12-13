-- Public status page (ADR-0013): monitors shown on it, and their daily
-- check counts, kept for 90 days whatever the probe result retention.
ALTER TABLE monitors
    ADD COLUMN public BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN public_name TEXT
        CHECK (public_name IS NULL OR (char_length(public_name) BETWEEN 1 AND 100));

CREATE TABLE monitor_daily_checks (
    monitor_id UUID NOT NULL REFERENCES monitors(id) ON DELETE CASCADE,
    -- UTC day.
    day DATE NOT NULL,
    checks INTEGER NOT NULL CHECK (checks >= 0),
    failures INTEGER NOT NULL CHECK (failures >= 0 AND failures <= checks),
    PRIMARY KEY (monitor_id, day)
);

-- Pruned by day (ADR-0005).
CREATE INDEX idx_monitor_daily_checks_day ON monitor_daily_checks (day);

INSERT INTO monitor_daily_checks (monitor_id, day, checks, failures)
SELECT monitor_id, (checked_at AT TIME ZONE 'UTC')::date, COUNT(*), COUNT(*) FILTER (WHERE status = 'failure')
FROM probe_results
GROUP BY 1, 2;
