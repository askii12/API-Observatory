-- Audit log (ADR-0020): one row per successful configuration change. No
-- foreign keys, so a record outlives the key that made it and the object it
-- names. No field values are stored, only field names.

CREATE TABLE audit_events (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    occurred_at TIMESTAMPTZ NOT NULL,
    actor TEXT NOT NULL CHECK (actor IN ('api_key', 'cli')),
    actor_key_id UUID,
    actor_key_name TEXT,
    action TEXT NOT NULL,
    target_type TEXT NOT NULL
        CHECK (target_type IN ('monitor', 'notification_channel', 'maintenance_window', 'api_key')),
    target_id UUID NOT NULL,
    target_name TEXT NOT NULL,
    fields TEXT[] NOT NULL DEFAULT '{}',
    request_id TEXT,
    CHECK ((actor = 'api_key') = (actor_key_id IS NOT NULL))
);

CREATE INDEX audit_events_occurred_at_idx ON audit_events (occurred_at DESC);
CREATE INDEX audit_events_target_idx ON audit_events (target_type, target_id, occurred_at DESC);
CREATE INDEX audit_events_actor_key_idx ON audit_events (actor_key_id, occurred_at DESC);
