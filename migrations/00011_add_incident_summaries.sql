-- AI incident summaries (ADR-0012): written on demand by an admin, replaced
-- when written again.
ALTER TABLE incidents
    ADD COLUMN summary TEXT,
    ADD COLUMN summary_model TEXT,
    ADD COLUMN summary_created_at TIMESTAMPTZ,
    ADD CHECK ((summary IS NULL) = (summary_created_at IS NULL));
