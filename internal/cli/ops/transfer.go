// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package ops

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"wiekko.net/internal/client"
)

// Transfer moves items to another product of the same server (FR-180).
type Transfer struct {
	Items      []string `json:"items" jsonschema:"the items to transfer: identifiers (DF-17, FR-12) or IDs of requirements, tasks and defects; everything below a requirement or task moves along"`
	To         string   `json:"to" jsonschema:"the product to transfer to: an alias from list_products, or a product ID"`
	Categories []string `json:"categories,omitempty" jsonschema:"categories of the target product for items whose category has no counterpart there: FR=SR files those of category FR under SR, a plain SR all of that kind; by prefix or name"`
	DryRun     bool     `json:"dry_run,omitempty" jsonschema:"only say what the transfer would do, with the new identifiers and everything the items lose"`
}

// TransferView is the outcome or preview of a transfer.
type TransferView struct {
	DryRun          bool   `json:"dry_run"`
	TargetProductID string `json:"target_product_id"`
	TargetProduct   string `json:"target_product"`
	// Items are in the order of the request, each followed by those below it.
	Items   []client.TransferItem    `json:"items"`
	Refused []client.TransferRefusal `json:"refused,omitempty"`
	// MissingCategories need a choice before the transfer can take place.
	MissingCategories []client.TransferCategory `json:"missing_categories,omitempty"`
	TargetCategories  []client.TransferCategory `json:"target_categories,omitempty"`
}

// TransferItems transfers items (defects: owner here and tester there;
// requirements and tasks: owner of both), all of them or none.
func (s *Session) TransferItems(ctx context.Context, in Transfer) (*TransferView, error) {
	if len(in.Items) == 0 {
		return nil, errors.New("name at least one item to transfer")
	}
	if strings.TrimSpace(in.To) == "" {
		return nil, errors.New("name the product to transfer to")
	}
	to := strings.TrimSpace(in.To)
	if s.TargetProduct != nil {
		var err error
		if to, err = s.TargetProduct(to); err != nil {
			return nil, err
		}
	}
	p, err := s.C.TransferItems(ctx, s.ProductID, client.Transfer{
		TargetProductID: to, Items: in.Items, Categories: in.Categories, DryRun: in.DryRun,
	})
	if err != nil {
		return nil, err
	}
	return &TransferView{
		DryRun: p.DryRun, TargetProductID: p.TargetProduct.ID, TargetProduct: p.TargetProduct.Name,
		Items: p.Items, Refused: p.Refused, MissingCategories: p.MissingCategories, TargetCategories: p.TargetCategories,
	}, nil
}

// MovedError reports an item that was transferred to another product. Reads
// follow it there; everything else has to be asked of that product, where
// other identifiers in the command would mean other items.
type MovedError struct {
	Ref, ProductID, Identifier string
}

func (e *MovedError) Error() string {
	return fmt.Sprintf("%s was moved to the product %s, where it is %s; repeat the command with --product and that identifier", e.Ref, e.ProductID, e.Identifier)
}

// fetchRequirement fetches a requirement or task of the session's product.
func (s *Session) fetchRequirement(ctx context.Context, ref string) (*client.Requirement, error) {
	r, err := s.C.Requirement(ctx, s.ProductID, ref)
	if err == nil && r.ProductID != "" && r.ProductID != s.ProductID {
		return nil, &MovedError{Ref: ref, ProductID: r.ProductID, Identifier: r.Identifier}
	}
	return r, err
}

// follow returns the session to show an item with: this one, or one of the
// product it was transferred to, and where that is.
func (s *Session) follow(ctx context.Context, productID, ref string) (*Session, *MovedFrom) {
	if productID == "" || productID == s.ProductID {
		return s, nil
	}
	to := NewSession(s.C, productID)
	moved := &MovedFrom{Ref: ref, ProductID: productID}
	if p, err := to.Product(ctx); err == nil {
		moved.Product = p.Name
	}
	return to, moved
}

// MovedFrom tells that an item shown was transferred to another product since
// it had the reference asked for.
type MovedFrom struct {
	Ref       string `json:"ref"`
	ProductID string `json:"product_id"`
	Product   string `json:"product,omitempty"`
}
