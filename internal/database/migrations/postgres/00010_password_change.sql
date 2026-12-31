-- Set while a user still has a password someone else chose for them: at the
-- next sign-in they have to replace it before anything else (FR-182).
-- Existing accounts are not affected.
ALTER TABLE users ADD COLUMN must_change_password BOOLEAN NOT NULL DEFAULT FALSE;
