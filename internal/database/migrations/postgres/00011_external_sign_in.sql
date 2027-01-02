-- Sign-in through an external OpenID Connect provider (FR-184).

-- The accounts connected to a provider. A person is recognised by issuer and
-- subject identifier. The subject is personal data, so it lives encrypted in
-- personal_data (owner_table 'external_identities', field 'subject') with a
-- lookup hash over issuer and subject. An account created through the provider
-- has an empty users.password_hash until its owner sets a password.
CREATE TABLE IF NOT EXISTS external_identities (
    id         UUID PRIMARY KEY,
    user_id    UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    issuer     TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL,
    UNIQUE(user_id, issuer)
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_pd_unique_external_subject
    ON personal_data(blind_index)
    WHERE owner_table = 'external_identities' AND field_name = 'subject';

-- Trips to the provider that are under way, and sign-ups waiting for the
-- person to choose a username. The id is the SHA-256 of the token in the
-- browser's cookie. session_id is the (hashed) session that started a trip to
-- connect or confirm; the trip ends with it. payload holds what the provider
-- said about a person without an account, encrypted.
CREATE TABLE IF NOT EXISTS external_flows (
    id              TEXT PRIMARY KEY,
    purpose         TEXT NOT NULL,
    user_id         UUID REFERENCES users(id) ON DELETE CASCADE,
    session_id      TEXT REFERENCES sessions(id) ON DELETE CASCADE,
    invitation_hash TEXT NOT NULL DEFAULT '',
    return_to       TEXT NOT NULL DEFAULT '',
    payload         TEXT NOT NULL DEFAULT '',
    payload_key_id  TEXT NOT NULL DEFAULT '',
    created_at      TIMESTAMPTZ NOT NULL,
    expires_at      TIMESTAMPTZ NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_external_flows_expires_at ON external_flows(expires_at);

-- Whether a session was opened through the provider (it may count as a second
-- factor then), and when its user last confirmed who they are there.
ALTER TABLE sessions ADD COLUMN via_provider BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE sessions ADD COLUMN confirmed_at TIMESTAMPTZ;
