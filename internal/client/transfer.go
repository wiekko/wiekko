// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package client

import (
	"context"
	"net/http"
)

// Transfer moves items to another product of the server (FR-180).
type Transfer struct {
	TargetProductID string   `json:"target_product_id"`
	Items           []string `json:"items"`
	Categories      []string `json:"categories,omitempty"`
	DryRun          bool     `json:"dry_run,omitempty"`
}

// TransferPlan is what a transfer does or did.
type TransferPlan struct {
	DryRun        bool `json:"dry_run"`
	TargetProduct struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"target_product"`
	Items             []TransferItem     `json:"items"`
	Refused           []TransferRefusal  `json:"refused"`
	MissingCategories []TransferCategory `json:"missing_categories"`
	TargetCategories  []TransferCategory `json:"target_categories"`
}

// TransferItem is one item of a transfer and what it does not keep.
type TransferItem struct {
	ID              string         `json:"id"`
	Kind            string         `json:"kind"`
	Title           string         `json:"title"`
	OldIdentifier   string         `json:"old_identifier"`
	NewIdentifier   string         `json:"new_identifier"`
	MovesWithParent bool           `json:"moves_with_parent"`
	StatusFrom      string         `json:"status_from"`
	StatusTo        string         `json:"status_to"`
	CategoryFrom    string         `json:"category_from"`
	CategoryTo      string         `json:"category_to"`
	Cleared         []TransferLoss `json:"cleared"`
	RemovedLinks    []TransferLink `json:"removed_links"`
}

// TransferLoss is a value an item does not keep.
type TransferLoss struct {
	Field string `json:"field"`
	Value string `json:"value"`
}

// TransferLink is a link an item does not keep.
type TransferLink struct {
	Type  string `json:"type"`
	Label string `json:"label"`
}

// TransferRefusal is an item that cannot be transferred, and why.
type TransferRefusal struct {
	Item   string `json:"item"`
	Reason string `json:"reason"`
}

// TransferCategory is a requirement or task category.
type TransferCategory struct {
	ID         string `json:"id"`
	Prefix     string `json:"prefix"`
	Name       string `json:"name"`
	EntityType string `json:"entity_type"`
}

// TransferItems transfers items, or with DryRun says what that would do.
func (c *Client) TransferItems(ctx context.Context, productID string, in Transfer) (*TransferPlan, error) {
	return send[TransferPlan](ctx, c, http.MethodPost, productPath(productID, "transfers"), in)
}
