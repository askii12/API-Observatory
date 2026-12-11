-- Availability objective per monitor (ADR-0008). NULL means no SLO.
-- NUMERIC keeps targets exact: 99.9 stays 99.9.

ALTER TABLE monitors
    ADD COLUMN slo_target NUMERIC(6, 3)
        CHECK (slo_target IS NULL OR (slo_target >= 50 AND slo_target <= 99.999));
