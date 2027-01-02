-- Items that were transferred to another product (FR-180).

-- One row per item and product it has left. It keeps the number the item had
-- there, which the product never assigns again, and leads the old identifier
-- and old links to the item. Returning to the product, the item gets its
-- number back and the row goes. item_id has no foreign key: a number stays
-- taken even when the item is deleted in its new product.
CREATE TABLE IF NOT EXISTS transferred_items (
    product_id      UUID NOT NULL REFERENCES products(id) ON DELETE CASCADE,
    item_id         UUID NOT NULL,
    kind            TEXT NOT NULL CHECK (kind IN ('requirement', 'task', 'defect')),
    prefix          TEXT NOT NULL,
    sequence_number INTEGER NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (product_id, item_id)
);
CREATE INDEX IF NOT EXISTS idx_transferred_items_number ON transferred_items(product_id, sequence_number);
