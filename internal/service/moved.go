// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"wiekko.net/internal/model"
)

// MovedError reports that an item was transferred to another product
// (FR-180). It wraps ErrNotFound: in the product asked for, the item no longer
// exists. Where it went is filled in only for users with access to the product
// it is in; the others learn no more than that it moved.
type MovedError struct {
	OldIdentifier string
	Kind          string // "requirement", "task" or "defect"
	ItemID        string

	ProductID   string // "" if the user has no access to it
	ProductName string
	Identifier  string // the current one
}

func (e *MovedError) Error() string {
	if e.ProductID == "" {
		return e.OldIdentifier + " was moved to another product"
	}
	return fmt.Sprintf("%s was moved to the product %q (%s), where it is %s", e.OldIdentifier, e.ProductName, e.ProductID, e.Identifier)
}

func (e *MovedError) Unwrap() error { return ErrNotFound }

// movedItem returns where the item went if it left the product, or nil. The
// caller has checked the user's access to productID.
func (s *BacklogService) movedItem(ctx context.Context, user *model.User, productID, id string) *MovedError {
	if s.transfers == nil {
		return nil
	}
	t, err := s.transfers.Get(ctx, productID, id)
	if err != nil {
		return nil
	}
	return s.whereTo(ctx, user, t)
}

// whereTo finds a transferred item's place, or nil if it has been deleted
// there.
func (s *BacklogService) whereTo(ctx context.Context, user *model.User, t *model.TransferredItem) *MovedError {
	e := &MovedError{OldIdentifier: t.Identifier(), Kind: t.Kind, ItemID: t.ItemID}
	productID, identifier := "", ""
	if t.Kind == model.OwnerTypeDefect {
		d, err := s.defects.GetByID(ctx, t.ItemID)
		if err != nil {
			return nil
		}
		productID, identifier = d.ProductID, d.Identifier
	} else {
		r, err := s.requirements.GetByID(ctx, t.ItemID)
		if err != nil {
			return nil
		}
		productID = r.ProductID
		if c, err := s.categories.GetByID(ctx, r.CategoryID); err == nil {
			identifier = model.EntityIdentifier(c.Prefix, r.SequenceNumber)
		}
	}
	if _, err := s.authz.RequireRole(ctx, user, productID, model.RoleViewer); err != nil {
		return e
	}
	p, err := s.products.GetByID(ctx, productID)
	if err != nil {
		return e
	}
	e.ProductID, e.ProductName, e.Identifier = productID, p.Name, identifier
	return e
}

// movedByIdentifier finds an item that left the product by the identifier it
// had there.
func (s *BacklogService) movedByIdentifier(ctx context.Context, user *model.User, productID, prefix string, seq int, defect bool) *MovedError {
	if s.transfers == nil {
		return nil
	}
	items, err := s.transfers.ListByNumber(ctx, productID, seq)
	if err != nil {
		return nil
	}
	for _, t := range items {
		if strings.EqualFold(t.Prefix, prefix) && (t.Kind == model.OwnerTypeDefect) == defect {
			return s.whereTo(ctx, user, t)
		}
	}
	return nil
}

// Moved reports where an item went that was transferred out of the product,
// or nil if it was not. Requires viewer role.
func (s *BacklogService) Moved(ctx context.Context, user *model.User, productID, id string) *MovedError {
	if _, err := uuid.Parse(id); err != nil {
		return nil
	}
	if _, err := s.authz.RequireRole(ctx, user, productID, model.RoleViewer); err != nil {
		return nil
	}
	return s.movedItem(ctx, user, productID, id)
}

// NamedDefect is a defect as a campaign result of the product shows it.
type NamedDefect struct {
	ID         string
	Identifier string
	Title      string // empty for a transferred defect the user cannot read
	StatusID   string // empty for a transferred defect
	Closed     bool
	// Moved marks a defect that was transferred to another product.
	Moved bool
}

// Label names the defect in one line, e.g. "DF-17 Login fails".
func (d *NamedDefect) Label() string {
	switch {
	case !d.Moved:
		return d.Identifier + " " + d.Title
	case d.Title == "":
		return d.Identifier + " (moved to another product)"
	}
	return d.Identifier + " " + d.Title + " (moved)"
}

// NameDefect names a defect that a campaign result of the product refers to,
// which may have been transferred since (FR-180): it keeps the identifier it
// had here, and its title and state show only to those who may read it in its
// new product. Requires viewer role.
func (s *BacklogService) NameDefect(ctx context.Context, user *model.User, productID, id string) (*NamedDefect, error) {
	if _, err := s.authz.RequireRole(ctx, user, productID, model.RoleViewer); err != nil {
		return nil, err
	}
	d, err := s.defects.GetByID(ctx, id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("%w: defect", ErrNotFound)
		}
		return nil, err
	}
	n := &NamedDefect{ID: d.ID, Identifier: d.Identifier, Title: d.Title, StatusID: d.StatusID}
	if d.ProductID != productID {
		moved := s.movedItem(ctx, user, productID, id)
		if moved == nil {
			return nil, fmt.Errorf("%w: defect", ErrNotFound)
		}
		n = &NamedDefect{ID: d.ID, Identifier: moved.OldIdentifier, Moved: true}
		if moved.ProductID == "" {
			return n, nil
		}
		n.Title = d.Title
	}
	if d.StatusID != "" {
		if st, err := s.statuses.GetByID(ctx, d.StatusID); err == nil {
			n.Closed = st.IsClosed
		}
	}
	return n, nil
}
