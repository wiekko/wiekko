// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"wiekko.net/internal/model"
)

// TransferStore moves requirements, tasks and defects between products and
// remembers where they were (FR-180). Callers combine its calls in one
// transaction and hold the backlog sequence locks of both products.
type TransferStore interface {
	// Record remembers the item's number in the product it leaves.
	Record(ctx context.Context, t *model.TransferredItem) error
	// Forget drops the record of an item that returns to the product.
	Forget(ctx context.Context, productID, itemID string) error
	// Get returns the record of an item that left the product.
	Get(ctx context.Context, productID, itemID string) (*model.TransferredItem, error)
	// ListByNumber returns the items that left the product with the number:
	// one, or two from before the kinds shared a sequence (FR-176).
	ListByNumber(ctx context.Context, productID string, seq int) ([]*model.TransferredItem, error)
	// TakenNumbers returns the numbers of the product's backlog sequence
	// that items have or had before they were transferred.
	TakenNumbers(ctx context.Context, productID string) (map[int]bool, error)

	// MoveRequirement and MoveDefect store an item under its new product and
	// number, with all fields that depend on the product.
	MoveRequirement(ctx context.Context, r *model.Requirement) error
	MoveDefect(ctx context.Context, d *model.Defect) error
	// MoveComments moves the item's comments to the product.
	MoveComments(ctx context.Context, ownerType, ownerID, productID string) error
	// MoveAttachment moves an attachment to the product and its new path.
	MoveAttachment(ctx context.Context, id, productID, storagePath string) error
	// MoveHistory moves the audit entries of the item, its comments and its
	// attachments from one product to another.
	MoveHistory(ctx context.Context, ownerType, ownerID, fromProductID, toProductID string) error
}

type transferStore struct {
	db *DB
}

const transferColumns = `product_id, item_id, kind, prefix, sequence_number, created_at`

func scanTransfer(sc scanner) (*model.TransferredItem, error) {
	var t model.TransferredItem
	if err := sc.Scan(&t.ProductID, &t.ItemID, &t.Kind, &t.Prefix, &t.SequenceNumber, &t.CreatedAt); err != nil {
		return nil, err
	}
	return &t, nil
}

func (s *transferStore) Record(ctx context.Context, t *model.TransferredItem) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO transferred_items (`+transferColumns+`) VALUES (?, ?, ?, ?, ?, ?)`,
		t.ProductID, t.ItemID, t.Kind, t.Prefix, t.SequenceNumber, t.CreatedAt)
	return err
}

func (s *transferStore) Forget(ctx context.Context, productID, itemID string) error {
	_, err := s.db.ExecContext(ctx,
		`DELETE FROM transferred_items WHERE product_id = ? AND item_id = ?`, productID, itemID)
	return err
}

func (s *transferStore) Get(ctx context.Context, productID, itemID string) (*model.TransferredItem, error) {
	t, err := scanTransfer(s.db.QueryRowContext(ctx,
		`SELECT `+transferColumns+` FROM transferred_items WHERE product_id = ? AND item_id = ?`, productID, itemID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("transferred item not found: %w", err)
	}
	return t, err
}

func (s *transferStore) ListByNumber(ctx context.Context, productID string, seq int) ([]*model.TransferredItem, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+transferColumns+` FROM transferred_items
		 WHERE product_id = ? AND sequence_number = ? ORDER BY created_at, item_id`, productID, seq)
	if err != nil {
		return nil, err
	}
	defer closeRows(rows)
	var out []*model.TransferredItem
	for rows.Next() {
		t, err := scanTransfer(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *transferStore) TakenNumbers(ctx context.Context, productID string) (map[int]bool, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT sequence_number FROM requirements WHERE product_id = ?
		 UNION SELECT sequence_number FROM defects WHERE product_id = ?
		 UNION SELECT sequence_number FROM transferred_items WHERE product_id = ?`,
		productID, productID, productID)
	if err != nil {
		return nil, err
	}
	defer closeRows(rows)
	taken := make(map[int]bool)
	for rows.Next() {
		var n int
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		taken[n] = true
	}
	return taken, rows.Err()
}

func (s *transferStore) MoveRequirement(ctx context.Context, r *model.Requirement) error {
	return requireChanged(s.db.ExecContext(ctx,
		`UPDATE requirements SET product_id = ?, sequence_number = ?, parent_id = ?, category_id = ?,
		 status_id = ?, milestone_id = ?, sprint_id = ?, estimation = ?, is_active = ?, updated_at = ?
		 WHERE id = ?`,
		r.ProductID, r.SequenceNumber, nullableText(r.ParentID), r.CategoryID,
		nullableText(r.StatusID), nullableText(r.MilestoneID), nullableText(r.SprintID),
		nullableText(r.Estimation), r.IsActive, r.UpdatedAt, r.ID))
}

func (s *transferStore) MoveDefect(ctx context.Context, d *model.Defect) error {
	return requireChanged(s.db.ExecContext(ctx,
		`UPDATE defects SET product_id = ?, sequence_number = ?, status_id = ?, milestone_id = ?,
		 sprint_id = ?, environment_id = ?, estimation = ?, is_active = ?, updated_at = ?
		 WHERE id = ?`,
		d.ProductID, d.SequenceNumber, nullableText(d.StatusID), nullableText(d.MilestoneID),
		nullableText(d.SprintID), nullableText(d.EnvironmentID), nullableText(d.Estimation),
		d.IsActive, d.UpdatedAt, d.ID))
}

func (s *transferStore) MoveComments(ctx context.Context, ownerType, ownerID, productID string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE comments SET product_id = ? WHERE owner_type = ? AND owner_id = ?`, productID, ownerType, ownerID)
	return err
}

func (s *transferStore) MoveAttachment(ctx context.Context, id, productID, storagePath string) error {
	return requireChanged(s.db.ExecContext(ctx,
		`UPDATE attachments SET product_id = ?, storage_path = ? WHERE id = ?`, productID, storagePath, id))
}

func (s *transferStore) MoveHistory(ctx context.Context, ownerType, ownerID, fromProductID, toProductID string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE audit_trail SET product_id = ?
		 WHERE product_id = ? AND (
		       (entity_type = ? AND entity_id = ?)
		    OR (entity_type = 'comment' AND entity_id IN (SELECT id FROM comments WHERE owner_type = ? AND owner_id = ?))
		    OR (entity_type = 'attachment' AND entity_id IN (SELECT id FROM attachments WHERE owner_type = ? AND owner_id = ?)))`,
		toProductID, fromProductID, ownerType, ownerID, ownerType, ownerID, ownerType, ownerID)
	return err
}
