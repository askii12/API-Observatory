-- Response assertions (ADR-0019): the status codes a check expects (empty:
-- any 2xx or 3xx) and text its body must contain.

ALTER TABLE monitors
    ADD COLUMN expected_status_codes INTEGER[] NOT NULL DEFAULT '{}'
        CHECK (
            cardinality(expected_status_codes) <= 10
            AND 100 <= ALL (expected_status_codes)
            AND 599 >= ALL (expected_status_codes)
        ),
    ADD COLUMN body_contains TEXT
        CHECK (char_length(body_contains) BETWEEN 1 AND 256);
