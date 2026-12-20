-- Monitor tags and status page group (ADR-0022). Tags are validated by the
-- API (lower case, 1-32 characters); the database bounds count and size.

ALTER TABLE monitors
    ADD COLUMN tags TEXT[] NOT NULL DEFAULT '{}'
        CHECK (cardinality(tags) <= 10 AND array_position(tags, NULL) IS NULL),
    ADD COLUMN status_group TEXT
        CHECK (status_group IS NULL OR char_length(status_group) BETWEEN 1 AND 60);

CREATE INDEX monitors_tags_idx ON monitors USING GIN (tags);
