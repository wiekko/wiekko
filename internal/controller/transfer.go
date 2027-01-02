// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package controller

import (
	"errors"
	"net/http"

	"wiekko.net/internal/httputil"
	"wiekko.net/internal/middleware"
	"wiekko.net/internal/model"
	"wiekko.net/internal/service"
)

// TransferController moves requirements, tasks and defects to another product
// through the REST API (FR-180).
type TransferController struct {
	transfer *service.TransferService
}

// NewTransfer creates a TransferController.
func NewTransfer(transfer *service.TransferService) *TransferController {
	return &TransferController{transfer: transfer}
}

// Create handles POST /products/{productId}/transfers. With dry_run nothing
// changes; the answer is the same plan either way.
func (c *TransferController) Create(w http.ResponseWriter, r *http.Request) {
	user := middleware.UserFromContext(r.Context())
	var req struct {
		TargetProductID string   `json:"target_product_id"`
		Items           []string `json:"items"`
		Categories      []string `json:"categories"`
		DryRun          bool     `json:"dry_run"`
	}
	if !httputil.DecodeJSON(w, r, &req) {
		return
	}
	in := service.TransferRequest{ProductID: r.PathValue("productId"), TargetID: req.TargetProductID, Items: req.Items, Categories: req.Categories}
	do := c.transfer.Transfer
	if req.DryRun {
		do = c.transfer.Preview
	}
	plan, err := do(r.Context(), user, in)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	httputil.JSON(w, http.StatusOK, transferToJSON(plan, req.DryRun))
}

func transferToJSON(plan *service.TransferPlan, dryRun bool) map[string]any {
	items := make([]map[string]any, 0, len(plan.Items))
	for _, it := range plan.Items {
		cleared := make([]map[string]any, 0, len(it.Cleared))
		for _, l := range it.Cleared {
			cleared = append(cleared, map[string]any{"field": l.Field, "value": l.Value})
		}
		links := make([]map[string]any, 0, len(it.Links))
		for _, l := range it.Links {
			links = append(links, map[string]any{"type": l.Type, "label": l.Label})
		}
		items = append(items, map[string]any{
			"id": it.ID, "kind": it.Kind, "title": it.Title,
			"old_identifier": it.OldIdentifier, "new_identifier": nullable(it.NewIdentifier),
			"moves_with_parent": it.Along, "status_from": it.StatusFrom, "status_to": it.StatusTo,
			"category_from": it.CategoryFrom, "category_to": it.Category,
			"cleared": cleared, "removed_links": links,
		})
	}
	refused := make([]map[string]any, 0, len(plan.Refused))
	for _, r := range plan.Refused {
		refused = append(refused, map[string]any{"item": r.Ref, "reason": refusalText(r.Err)})
	}
	return map[string]any{
		"dry_run":            dryRun,
		"target_product":     map[string]any{"id": plan.Target.ID, "name": plan.Target.Name},
		"items":              items,
		"refused":            refused,
		"missing_categories": transferCategoriesToJSON(plan.Missing),
		"target_categories":  transferCategoriesToJSON(plan.TargetCategories),
	}
}

func transferCategoriesToJSON(categories []*model.Category) []map[string]any {
	out := make([]map[string]any, 0, len(categories))
	for _, c := range categories {
		out = append(out, map[string]any{"id": c.ID, "prefix": c.Prefix, "name": c.Name, "entity_type": c.EntityType})
	}
	return out
}

// refusalText says why an item cannot be transferred.
func refusalText(err error) string {
	var moved *service.MovedError
	if errors.As(err, &moved) {
		return moved.Error()
	}
	return errorText(err)
}
