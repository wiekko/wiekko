-- Kinds of notifications a user has switched off (FR-126). Only these are
-- stored, so every kind is on for new users, and new kinds for everyone.
CREATE TABLE IF NOT EXISTS notification_mutes (
    user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    kind    TEXT NOT NULL,
    PRIMARY KEY (user_id, kind)
);
