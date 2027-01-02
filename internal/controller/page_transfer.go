// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package controller

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"wiekko.net/internal/middleware"
	"wiekko.net/internal/model"
	"wiekko.net/internal/service"
	"wiekko.net/web/templates"
	productpage "wiekko.net/web/templates/pages/product"
	"wiekko.net/web/templates/patterns"
)

// Transferring items to another product in the web UI (FR-180). It is one of
// the bulk operations, and the same dialog opens from an item's page with
// just that item.

// bulkTransfer is the transfer among the bulk actions. BulkService does not
// know it: a transfer happens for all items at once.
const bulkTransfer service.BulkAction = "transfer"

// WithTransfer lets the controller transfer items to other products.
func (c *PageProductController) WithTransfer(transfer *service.TransferService) *PageProductController {
	c.transfer = transfer
	return c
}

// transferPreviewURL opens the transfer dialog of a table's items.
func transferPreviewURL(productID, collection string) string {
	return "/products/" + productID + "/" + collection + "/bulk/preview"
}

// transferChoiceField is the form field choosing the target's category for
// the items of a source category.
const transferChoiceField = "category-"

// transferPreview renders the transfer dialog. ids is the whole selection.
func (c *PageProductController) transferPreview(w http.ResponseWriter, r *http.Request, user *model.User, productID string, t bulkTable, f bulkForm, ids []string) {
	props := patterns.TransferConfirmProps{
		PreviewURL: transferPreviewURL(productID, t.collection),
		ApplyURL:   "/products/" + productID + "/" + t.collection + "/bulk/apply",
		Selection:  strings.Join(ids, ","),
		State:      f.state,
	}
	if r.PostFormValue("single") == "" {
		props.TableTarget = "#" + t.region()
	}
	defer func() {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_ = patterns.TransferConfirm(props).Render(r.Context(), w)
	}()

	targets, err := c.transfer.Targets(r.Context(), user, productID, t.kind)
	if err != nil {
		props.Problem = errorText(err)
		return
	}
	for _, p := range targets {
		props.Products = append(props.Products, templates.SelectOption{Value: p.ID, Label: p.Name})
	}
	if len(targets) == 0 {
		role := "an owner"
		if t.defect() {
			role = "at least a tester"
		}
		props.Problem = "There is no product to transfer " + t.plural + " to: you need to be an owner of this product and " + role + " of the other one."
		return
	}
	target := r.PostFormValue("target")
	if !slices.ContainsFunc(targets, func(p *model.Product) bool { return p.ID == target }) {
		if len(targets) > 1 {
			return // choose first
		}
		target = targets[0].ID
	}
	props.Target = target

	req := service.TransferRequest{ProductID: productID, TargetID: target, Items: ids}
	plan, err := c.transfer.Preview(r.Context(), user, req)
	if err == nil && len(plan.Missing) > 0 {
		// Without a choice yet, the first category stands in.
		props.Choices, req.Categories = transferChoices(r, plan)
		plan, err = c.transfer.Preview(r.Context(), user, req)
	}
	if err != nil {
		props.Problem = transferProblem(err)
		return
	}

	refused := map[string]bool{}
	reasons := map[string]int{}
	namer := &bulkNamer{c: c, r: r, user: user, product: productID, table: t}
	for _, x := range plan.Refused {
		refused[x.Ref] = true
		reason := transferProblem(x.Err)
		i, seen := reasons[reason]
		if !seen {
			i = len(props.Refused)
			reasons[reason] = i
			props.Refused = append(props.Refused, patterns.BulkRefusal{Reason: reason})
		}
		props.Refused[i].Items = append(props.Refused[i].Items, namer.item(x.Ref))
	}
	var allowed []string
	for _, id := range ids {
		if !refused[id] {
			allowed = append(allowed, id)
		}
	}
	props.IDs = strings.Join(allowed, ",")
	for _, it := range plan.Items {
		props.Rows = append(props.Rows, transferRow(it))
	}
	if len(props.Rows) == 0 {
		props.Problem = "None of the selected items can be transferred."
	}
}

// transferChoices offers the target's categories for those without a
// counterpart there, and reads what the form has chosen so far.
func transferChoices(r *http.Request, plan *service.TransferPlan) (choices []patterns.TransferChoice, categories []string) {
	for _, m := range plan.Missing {
		ch := patterns.TransferChoice{Source: m.Prefix + " — " + m.Name, Name: transferChoiceField + m.ID}
		chosen := r.PostFormValue(ch.Name)
		for _, cat := range plan.TargetCategories {
			if cat.EntityType != m.EntityType {
				continue
			}
			ch.Options = append(ch.Options, templates.SelectOption{Value: cat.ID, Label: cat.Prefix + " — " + cat.Name})
			if ch.Value == "" || cat.ID == chosen {
				ch.Value = cat.ID
			}
		}
		choices = append(choices, ch)
		categories = append(categories, m.ID+"="+ch.Value)
	}
	return choices, categories
}

func transferRow(it *service.TransferItem) patterns.TransferRow {
	row := patterns.TransferRow{Old: it.OldIdentifier, New: it.NewIdentifier, Title: it.Title, Along: it.Along, Status: it.StatusTo}
	word := func(s string) string {
		s = strings.ReplaceAll(s, "_", " ")
		return strings.ToUpper(s[:1]) + s[1:]
	}
	for _, l := range it.Cleared {
		row.Lost = append(row.Lost, word(l.Field)+": "+l.Value)
	}
	for _, l := range it.Links {
		row.Lost = append(row.Lost, "Link to "+strings.ReplaceAll(l.Type, "_", " ")+": "+l.Label)
	}
	return row
}

// transferProblem words an error of a transfer for a person to read.
func transferProblem(err error) string {
	return bulkReason(errors.New(strings.TrimPrefix(refusalText(err), service.ErrTransferInvalid.Error()+": ")))
}

// transferApply moves the confirmed items, then shows the single item in its
// new place or the table without the items that left.
func (c *PageProductController) transferApply(w http.ResponseWriter, r *http.Request, user *model.User, productID string, t bulkTable, f bulkForm) {
	req := service.TransferRequest{ProductID: productID, TargetID: r.PostFormValue("target"), Items: f.ids}
	for field, values := range r.PostForm {
		if source, ok := strings.CutPrefix(field, transferChoiceField); ok && len(values) > 0 {
			req.Categories = append(req.Categories, source+"="+values[0])
		}
	}
	plan, err := c.transfer.Transfer(r.Context(), user, req)
	if err != nil {
		status := http.StatusUnprocessableEntity
		if errors.Is(err, service.ErrForbidden) {
			status = http.StatusForbidden
		}
		http.Error(w, transferProblem(err), status)
		return
	}
	if r.PostFormValue("single") != "" && len(f.ids) == 1 {
		w.Header().Set("HX-Redirect", "/products/"+plan.Target.ID+"/"+t.collection+"/"+f.ids[0])
		w.WriteHeader(http.StatusOK)
		return
	}
	table, err := c.bulkTableContent(r, user, productID, t, f.state)
	if err != nil {
		http.Error(w, errorText(err), http.StatusUnprocessableEntity)
		return
	}
	items := "1 item"
	if n := len(plan.Items); n != 1 {
		items = fmt.Sprintf("%d items", n)
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("HX-Trigger", "bulkApplied")
	_ = table.Render(r.Context(), w)
	_ = patterns.BulkApplied("Transferred "+items+" to "+plan.Target.Name+".", "success").Render(r.Context(), w)
}

// FollowMoved answers reads of an item that was transferred to another
// product: links to its old place lead to the new one, or to a page that says
// no more than that it was moved if the user has no access there (FR-180).
func (c *PageProductController) FollowMoved(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user := middleware.UserFromContext(r.Context())
		parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/"), "/") // products/{id}/defects/{defectId}/…
		if user == nil || r.Method != http.MethodGet || len(parts) < 4 || parts[0] != "products" ||
			(parts[2] != "requirements" && parts[2] != "tasks" && parts[2] != "defects") {
			next.ServeHTTP(w, r)
			return
		}
		productID, collection := parts[1], parts[2]
		moved := c.backlog.Moved(r.Context(), user, productID, parts[3])
		if moved == nil || (moved.Kind == model.OwnerTypeDefect) != (collection == "defects") {
			next.ServeHTTP(w, r)
			return
		}
		itemURL := "/products/" + productID + "/" + collection + "/" + moved.ItemID
		if moved.ProductID != "" {
			itemURL = "/products/" + moved.ProductID + "/" + collection + "/" + moved.ItemID
		}
		if r.Header.Get("HX-Request") == "true" {
			// A part of a page of the old product: leave that page.
			w.Header().Set("HX-Redirect", itemURL)
			w.WriteHeader(http.StatusOK)
			return
		}
		if moved.ProductID != "" {
			if len(parts) > 4 {
				itemURL += "/" + strings.Join(parts[4:], "/")
			}
			to := url.URL{Path: itemURL, RawQuery: r.URL.RawQuery}
			http.Redirect(w, r, to.String(), http.StatusSeeOther)
			return
		}
		p, err := c.product.GetByID(r.Context(), user, productID)
		if err != nil {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusNotFound)
		_ = productpage.MovedPage(productpage.MovedPageProps{
			Meta:        templates.PageMeta{Title: p.Name + " - " + moved.OldIdentifier, CSRFToken: middleware.CSRFTokenFromContext(r.Context())},
			DisplayName: user.DisplayName, IsAdmin: user.IsAdmin, Product: p, Section: collection, Identifier: moved.OldIdentifier,
		}).Render(r.Context(), w)
	})
}
