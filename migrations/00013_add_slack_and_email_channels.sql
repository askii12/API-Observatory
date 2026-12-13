-- Slack and email notification channels (ADR-0014). Which fields a channel
-- has now depends on its type: webhooks have a URL and a secret, Slack
-- channels a URL, email channels recipients.
ALTER TABLE notification_channels
    DROP CONSTRAINT notification_channels_type_check,
    ADD CONSTRAINT notification_channels_type_check CHECK (type IN ('webhook', 'slack', 'email')),
    ALTER COLUMN url DROP NOT NULL,
    ALTER COLUMN secret DROP NOT NULL,
    ADD COLUMN recipients TEXT[],
    ADD CONSTRAINT notification_channels_url_by_type CHECK ((type = 'email') = (url IS NULL)),
    ADD CONSTRAINT notification_channels_secret_by_type CHECK ((type = 'webhook') = (secret IS NOT NULL)),
    ADD CONSTRAINT notification_channels_recipients_by_type CHECK ((type = 'email') = (recipients IS NOT NULL)),
    ADD CONSTRAINT notification_channels_recipients_count CHECK (
        recipients IS NULL OR cardinality(recipients) BETWEEN 1 AND 10
    );
