-- Notifications tell a user what happened to items that concern them (FR-125).
-- actor_id is NULL once that account is deleted. entity_type is the type of
-- every item the notification is about; detail depends on the kind (for
-- 'status' the name of the new status).
CREATE TABLE IF NOT EXISTS notifications (
    id          UUID PRIMARY KEY,
    user_id     UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    product_id  UUID NOT NULL REFERENCES products(id) ON DELETE CASCADE,
    actor_id    UUID REFERENCES users(id) ON DELETE SET NULL,
    kind        TEXT NOT NULL,
    entity_type TEXT NOT NULL,
    detail      TEXT NOT NULL DEFAULT '',
    created_at  TIMESTAMPTZ NOT NULL,
    read_at     TIMESTAMPTZ
);
CREATE INDEX IF NOT EXISTS idx_notifications_user ON notifications(user_id, created_at);
CREATE INDEX IF NOT EXISTS idx_notifications_created_at ON notifications(created_at);

-- The items of a notification: one, or several after a bulk operation. The
-- item is polymorphic, so deleting it removes these rows in the application.
CREATE TABLE IF NOT EXISTS notification_items (
    notification_id UUID NOT NULL REFERENCES notifications(id) ON DELETE CASCADE,
    entity_id       UUID NOT NULL,
    position        INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (notification_id, entity_id)
);
CREATE INDEX IF NOT EXISTS idx_notification_items_entity ON notification_items(entity_id);
