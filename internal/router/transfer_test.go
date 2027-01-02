// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package router

import (
	"context"
	"database/sql"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"wiekko.net/internal/access"
	"wiekko.net/internal/database/dbtest"
	"wiekko.net/internal/model"
	"wiekko.net/internal/service"
)

// TestTransferPages transfers items in the web UI (FR-180): from a defect's
// page and as a bulk operation, with the confirmation naming what is lost,
// and follows links to where the items were.
func TestTransferPages(t *testing.T) {
	dbtest.Each(t, func(t *testing.T, driver string, db *sql.DB) {
		e := newAccountEnv(t, driver, db)
		ctx := context.Background()
		pid := e.product.ID
		must := func(err error) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
		}
		resp, _ := e.post("/login", url.Values{"username": {"root"}, "password": {goodPassword}})
		var admin *http.Cookie
		for _, c := range resp.Cookies() {
			if c.Name == "wiekko_session" && c.Value != "" {
				admin = c
			}
		}
		dev := e.invite("dev", model.RoleDeveloper)
		owner := e.invite("olga", model.RoleOwner)
		send := func(cookie *http.Cookie, method, path string, htmx bool, form url.Values) (*http.Response, string) {
			t.Helper()
			r, err := http.NewRequest(method, e.srv.URL+path, strings.NewReader(form.Encode()))
			must(err)
			r.AddCookie(cookie)
			if method == http.MethodPost {
				r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
				r.Header.Set("X-CSRF-Token", csrfToken(t, e, cookie))
			}
			if htmx {
				r.Header.Set("HX-Request", "true")
			}
			resp, err := e.client().Do(r)
			must(err)
			return resp, readBody(t, resp)
		}
		defect := func(title string) *model.Defect {
			t.Helper()
			d, err := e.svc.Backlog.CreateDefect(ctx, e.admin, service.CreateDefectInput{ProductID: pid, Title: title})
			must(err)
			return d
		}
		d, d2 := defect("Broken sync"), defect("Broken cache")
		comp, err := e.svc.Component.CreateComponent(ctx, e.admin, service.CreateComponentInput{ProductID: pid, Name: "Engine"})
		must(err)
		must(e.svc.Backlog.AddDefectLink(ctx, e.admin, pid, d.ID, model.DefectLinkTargetComponent, comp.ID))
		page := "/products/" + pid + "/defects/" + d.ID
		preview := "/products/" + pid + "/defects/bulk/preview"

		if _, body := send(owner, http.MethodGet, page, false, nil); !strings.Contains(body, `hx-post="`+preview+`"`) {
			t.Error("an owner's defect page offers no transfer")
		}
		if _, body := send(dev, http.MethodGet, page, false, nil); strings.Contains(body, preview) {
			t.Error("a developer's defect page offers a transfer")
		}
		single := url.Values{"action": {"transfer"}, "ids": {d.ID}, "single": {"true"}}
		if _, body := send(owner, http.MethodPost, preview, true, single); !strings.Contains(body, "There is no product to transfer defects to") {
			t.Errorf("without another product: %s", body)
		}

		secret, err := e.svc.Product.Create(ctx, e.admin, service.CreateProductInput{Name: "Secret lair"})
		must(err)
		_, err = e.svc.Product.Create(ctx, e.admin, service.CreateProductInput{Name: "Annex"})
		must(err)
		if _, body := send(admin, http.MethodPost, preview, true, single); !strings.Contains(body, "Choose a product") || strings.Contains(body, "data-confirm-action") {
			t.Errorf("with two products to choose from: %s", body)
		}
		if _, body := send(owner, http.MethodPost, preview, true, single); strings.Contains(body, secret.Name) {
			t.Error("the dialog names a product the owner has no access to")
		}
		single.Set("target", secret.ID)
		if _, body := send(admin, http.MethodPost, preview, true, single); !strings.Contains(body, "Link to component: Engine") || !strings.Contains(body, d.Identifier) || !strings.Contains(body, "data-confirm-action") {
			t.Errorf("confirmation: %s", body)
		}
		if got, err := e.svc.Backlog.GetDefect(ctx, e.admin, pid, d.ID); err != nil || got.ProductID != pid {
			t.Fatalf("the confirmation moved the defect: %v", err)
		}
		apply := "/products/" + pid + "/defects/bulk/apply"
		if resp, _ := send(owner, http.MethodPost, apply, true, single); resp.StatusCode != http.StatusForbidden {
			t.Errorf("transfer to a product without access: status %d", resp.StatusCode)
		}
		there := "/products/" + secret.ID + "/defects/" + d.ID
		if resp, body := send(admin, http.MethodPost, apply, true, single); resp.Header.Get("HX-Redirect") != there {
			t.Fatalf("transfer: %d, to %q: %s", resp.StatusCode, resp.Header.Get("HX-Redirect"), body)
		}

		// Old links.
		if resp, _ := send(admin, http.MethodGet, page+"/tabs/comments?x=1", false, nil); resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != there+"/tabs/comments?x=1" {
			t.Errorf("old link: %d to %q", resp.StatusCode, resp.Header.Get("Location"))
		}
		if resp, _ := send(admin, http.MethodGet, page+"/tabs/comments", true, nil); resp.Header.Get("HX-Redirect") != there {
			t.Errorf("tab of the old page leads to %q", resp.Header.Get("HX-Redirect"))
		}
		resp, body := send(dev, http.MethodGet, page, false, nil)
		if resp.StatusCode != http.StatusNotFound || !strings.Contains(body, d.Identifier+" was moved to another product") ||
			strings.Contains(body, secret.Name) || strings.Contains(body, secret.ID) || strings.Contains(body, d.Title) {
			t.Errorf("old link without access: %d %s", resp.StatusCode, body)
		}
		if _, body := send(admin, http.MethodGet, there+"/tabs/history", true, nil); !strings.Contains(body, "Transferred from another product, where this was "+d.Identifier) {
			t.Errorf("history: %s", body)
		}

		// From the table.
		bulk := url.Values{"action": {"transfer"}, "ids": {d2.ID}, "target": {secret.ID}}
		if _, body := send(admin, http.MethodGet, "/products/"+pid+"/defects", false, nil); !strings.Contains(body, `data-bulk-action="transfer"`) {
			t.Error("the table offers no transfer")
		}
		if resp, body := send(admin, http.MethodPost, apply, true, bulk); resp.StatusCode != http.StatusOK || !strings.Contains(body, "Transferred 1 item to Secret lair.") || strings.Contains(body, d2.Title) {
			t.Errorf("bulk transfer: %d %s", resp.StatusCode, body)
		}

		// A category the target does not have is chosen in the dialog.
		cat, err := e.svc.Category.CreateCategory(ctx, e.admin, service.CreateCategoryInput{ProductID: pid, EntityType: "task", Name: "Chores", Prefix: "QX", Position: 9})
		must(err)
		task, err := e.svc.Backlog.CreateRequirement(ctx, e.admin, service.CreateRequirementInput{ProductID: pid, Kind: "task", CategoryID: cat.ID, Title: "Sweep"})
		must(err)
		cats, err := e.svc.Category.ListCategories(ctx, e.admin, secret.ID, "task")
		must(err)
		last := cats[len(cats)-1]
		choice := url.Values{"action": {"transfer"}, "ids": {task.ID}, "target": {secret.ID}, "single": {"true"}, "category-" + cat.ID: {last.ID}}
		if _, body := send(admin, http.MethodPost, "/products/"+pid+"/tasks/bulk/preview", true, choice); !strings.Contains(body, "category-"+cat.ID) || !strings.Contains(body, last.Prefix+"-") {
			t.Errorf("category choice: %s", body)
		}
		if resp, body := send(admin, http.MethodPost, "/products/"+pid+"/tasks/bulk/apply", true, choice); resp.Header.Get("HX-Redirect") == "" {
			t.Errorf("transfer with a category: %d %s", resp.StatusCode, body)
		}
	})
}

// TestTransferAPI transfers through the REST API and reads the items by
// their old identifiers (FR-180).
func TestTransferAPI(t *testing.T) {
	dbtest.Each(t, func(t *testing.T, driver string, db *sql.DB) {
		e := newAccountEnv(t, driver, db)
		ctx := context.Background()
		pid := e.product.ID
		must := func(err error) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
		}
		target, err := e.svc.Product.Create(ctx, e.admin, service.CreateProductInput{Name: "Secret lair"})
		must(err)
		token := func(in service.CreatePATInput) string {
			t.Helper()
			in.Name = "t"
			res, err := e.svc.PAT.Create(ctx, e.admin, in)
			must(err)
			return res.RawToken
		}
		full := token(service.CreatePATInput{Grants: access.FullAccess()})
		oneProduct := token(service.CreatePATInput{Grants: access.FullAccess(), ProductsRestricted: true, ProductIDs: []string{pid}})
		call := func(token, method, path, body string) (*http.Response, string) {
			t.Helper()
			req, err := http.NewRequest(method, e.srv.URL+"/api/v1/products/"+pid+path, strings.NewReader(body))
			must(err)
			req.Header.Set("Authorization", "Bearer "+token)
			if body != "" {
				req.Header.Set("Content-Type", "application/json")
			}
			resp, err := e.client().Do(req)
			must(err)
			return resp, readBody(t, resp)
		}
		d, err := e.svc.Backlog.CreateDefect(ctx, e.admin, service.CreateDefectInput{ProductID: pid, Title: "Broken"})
		must(err)
		body := func(dry string) string {
			return `{"target_product_id":"` + target.ID + `","items":["` + d.Identifier + `"],"dry_run":` + dry + `}`
		}
		if resp, out := call(oneProduct, http.MethodPost, "/transfers", body("false")); resp.StatusCode != http.StatusForbidden || strings.Contains(out, target.Name) {
			t.Errorf("token for one of the products: %d %s", resp.StatusCode, out)
		}
		if resp, out := call(full, http.MethodPost, "/transfers", body("true")); resp.StatusCode != http.StatusOK || !strings.Contains(out, `"old_identifier":"`+d.Identifier+`"`) {
			t.Errorf("dry run: %d %s", resp.StatusCode, out)
		}
		if resp, out := call(full, http.MethodGet, "/defects/"+d.Identifier, ""); resp.StatusCode != http.StatusOK {
			t.Fatalf("after the dry run: %d %s", resp.StatusCode, out)
		}
		if resp, out := call(full, http.MethodPost, "/transfers", body("false")); resp.StatusCode != http.StatusOK {
			t.Fatalf("transfer: %d %s", resp.StatusCode, out)
		}

		want := "/api/v1/products/" + target.ID + "/defects/" + d.ID
		for _, ref := range []string{d.Identifier, d.ID} {
			if resp, _ := call(full, http.MethodGet, "/defects/"+ref+"/links?a=b", ""); resp.StatusCode != http.StatusTemporaryRedirect || resp.Header.Get("Location") != want+"/links?a=b" {
				t.Errorf("read of %s: %d to %q", ref, resp.StatusCode, resp.Header.Get("Location"))
			}
		}
		if resp, out := call(oneProduct, http.MethodGet, "/defects/"+d.Identifier, ""); resp.StatusCode != http.StatusNotFound || !strings.Contains(out, `"MOVED"`) || strings.Contains(out, target.ID) || strings.Contains(out, target.Name) {
			t.Errorf("read without access: %d %s", resp.StatusCode, out)
		}
		if resp, out := call(full, http.MethodPatch, "/defects/"+d.Identifier, `{"title":"Changed"}`); resp.StatusCode != http.StatusNotFound || !strings.Contains(out, target.ID) {
			t.Errorf("write to the old place: %d %s", resp.StatusCode, out)
		}
	})
}
