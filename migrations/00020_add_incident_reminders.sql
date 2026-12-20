-- Incident reminders and acknowledgement (ADR-0023).

-- 0 turns reminders off; otherwise every 15 minutes to once a day.
ALTER TABLE monitors
    ADD COLUMN reminder_minutes INTEGER NOT NULL DEFAULT 0
        CHECK (reminder_minutes = 0 OR reminder_minutes BETWEEN 15 AND 1440);

-- The acknowledging key is kept by ID and name, without a foreign key, so
-- the record outlives the key (as in audit_events).
ALTER TABLE incidents
    ADD COLUMN acknowledged_at TIMESTAMPTZ,
    ADD COLUMN acknowledged_by_key_id UUID,
    ADD COLUMN acknowledged_by_name TEXT,
    ADD COLUMN reminded_at TIMESTAMPTZ,
    ADD COLUMN reminder_count INTEGER NOT NULL DEFAULT 0 CHECK (reminder_count >= 0),
    ADD CONSTRAINT incidents_acknowledged_check CHECK (
        (acknowledged_at IS NULL) = (acknowledged_by_key_id IS NULL)
        AND (acknowledged_at IS NULL) = (acknowledged_by_name IS NULL)
    );

-- Reminders repeat an event, so the outbox key gains the reminder's number;
-- opened and resolved keep 0 and still reach each channel once.
ALTER TABLE notifications
    ADD COLUMN sequence INTEGER NOT NULL DEFAULT 0 CHECK (sequence >= 0),
    DROP CONSTRAINT notifications_event_check,
    ADD CONSTRAINT notifications_event_check CHECK (
        event IN ('opened', 'resolved')
        OR (event = 'reminder' AND sequence > 0)
    ),
    DROP CONSTRAINT notifications_incident_id_channel_id_event_key,
    ADD CONSTRAINT notifications_incident_id_channel_id_event_sequence_key
        UNIQUE (incident_id, channel_id, event, sequence);

ALTER TABLE audit_events
    DROP CONSTRAINT audit_events_target_type_check,
    ADD CONSTRAINT audit_events_target_type_check CHECK (
        target_type IN ('monitor', 'notification_channel', 'maintenance_window', 'api_key', 'incident')
    );
