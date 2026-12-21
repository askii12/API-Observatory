-- Tag-based notification routing (ADR-0024). A channel with no tags receives
-- every incident; otherwise only incidents of monitors with any of its tags.
-- Tags are validated by the API, like monitor tags (ADR-0022).

ALTER TABLE notification_channels
    ADD COLUMN tags TEXT[] NOT NULL DEFAULT '{}'
        CHECK (cardinality(tags) <= 10 AND array_position(tags, NULL) IS NULL);
