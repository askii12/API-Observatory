-- API keys (ADR-0006). Only a SHA-256 hash of each key is stored.

CREATE TABLE api_keys (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),

    name TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 120),
    role TEXT NOT NULL CHECK (role IN ('admin', 'viewer')),

    -- The first characters of the key, to tell keys apart without the secret.
    prefix TEXT NOT NULL,
    -- SHA-256 of the whole key, hex. Requests are authenticated by looking
    -- it up, so it is unique and indexed.
    key_hash TEXT NOT NULL UNIQUE CHECK (length(key_hash) = 64),

    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    last_used_at TIMESTAMPTZ
);
