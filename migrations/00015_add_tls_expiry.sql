-- TLS certificate expiry (ADR-0017): the expiry each check saw, a warning
-- threshold per monitor, and a new incident kind.

ALTER TABLE probe_results
    ADD COLUMN tls_expires_at TIMESTAMPTZ;

-- 0 turns the warning off. Existing monitors get the default.
ALTER TABLE monitors
    ADD COLUMN tls_expiry_days INTEGER NOT NULL DEFAULT 14
        CHECK (tls_expiry_days BETWEEN 0 AND 365);

ALTER TABLE incidents
    DROP CONSTRAINT incidents_kind_check,
    ADD CONSTRAINT incidents_kind_check
        CHECK (kind IN ('down', 'slo_burn_fast', 'slo_burn_slow', 'latency_anomaly', 'tls_expiry'));
