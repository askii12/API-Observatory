-- Request method and headers (ADR-0021). Header values are write-only in
-- the API and stored as is, like notification channel secrets.

ALTER TABLE monitors
    ADD COLUMN method TEXT NOT NULL DEFAULT 'GET' CHECK (method IN ('GET', 'HEAD')),
    ADD COLUMN headers JSONB NOT NULL DEFAULT '[]'
        CHECK (jsonb_typeof(headers) = 'array' AND jsonb_array_length(headers) <= 10),
    ADD CONSTRAINT monitors_head_without_body_check CHECK (method = 'GET' OR body_contains IS NULL);
