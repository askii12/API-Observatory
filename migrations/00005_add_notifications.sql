-- Notification channels and the notification outbox (ADR-0004).

CREATE TABLE notification_channels (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),

    name TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 120),
    type TEXT NOT NULL CHECK (type IN ('webhook')),
    url TEXT NOT NULL,

    -- HMAC key for the webhook signature. Stored as is because signing
    -- needs it; the API never returns it.
    secret TEXT NOT NULL CHECK (length(secret) BETWEEN 16 AND 256),

    enabled BOOLEAN NOT NULL DEFAULT TRUE,

    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- One row per incident change and channel, written in the transaction that
-- opened or resolved the incident and delivered later by the worker.
CREATE TABLE notifications (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),

    -- Deleting a monitor (and so its incidents) or a channel drops its
    -- notifications, delivered or not.
    incident_id UUID NOT NULL
        REFERENCES incidents (id) ON DELETE CASCADE,
    channel_id UUID NOT NULL
        REFERENCES notification_channels (id) ON DELETE CASCADE,

    event TEXT NOT NULL CHECK (event IN ('opened', 'resolved')),
    status TEXT NOT NULL DEFAULT 'pending'
        CHECK (status IN ('pending', 'sent', 'failed')),

    attempts INTEGER NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    next_attempt_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    last_error TEXT,

    -- Delivery lease, as on monitors (ADR-0002).
    lease_owner TEXT,
    lease_expires_at TIMESTAMPTZ,

    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    sent_at TIMESTAMPTZ,

    -- An incident is opened and resolved once, so each event reaches each
    -- channel once.
    UNIQUE (incident_id, channel_id, event)
);

-- The notifier claims pending rows by due time.
CREATE INDEX idx_notifications_pending_due
    ON notifications (next_attempt_at)
    WHERE status = 'pending';

-- The unique constraint's index leads with incident_id; channel deletion
-- cascades need their own.
CREATE INDEX idx_notifications_channel
    ON notifications (channel_id);
