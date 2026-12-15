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

	"wiekko.net/internal/database/dbtest"
	"wiekko.net/internal/model"
)

// TestProductCoOwners covers products with several owners on the team page
// (FR-177): appointing them without giving up the role, their equal rights,
// demoting, removing and stepping down, and the protection of the last owner.
func TestProductCoOwners(t *testing.T) {
	dbtest.Each(t, func(t *testing.T, driver string, db *sql.DB) {
		e := newAccountEnv(t, driver, db)
		ctx := context.Background()
		team := "/products/" + e.product.ID + "/team"

		olga := e.invite("olga", model.RoleOwner)
		dev := e.invite("dev", model.RoleDeveloper)
		e.invite("tess", model.RoleTester)
		outsider := e.invite("nora", "")
		ids := map[string]string{}
		for _, name := range []string{"olga", "dev", "tess", "nora"} {
			u, err := e.st.User.GetByUsername(ctx, name)
			if err != nil {
				t.Fatal(err)
			}
			ids[name] = u.ID
		}

		do := func(cookie *http.Cookie, method, path string, form url.Values) (*http.Response, string) {
			t.Helper()
			req, err := http.NewRequest(method, e.srv.URL+path, strings.NewReader(form.Encode()))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req.AddCookie(cookie)
			req.Header.Set("X-CSRF-Token", csrfToken(t, e, cookie))
			req.Header.Set("HX-Request", "true")
			resp, err := e.client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			return resp, readBody(t, resp)
		}
		member := func(name string) string { return team + "/members/" + ids[name] }
		setRole := func(cookie *http.Cookie, name, role, query string) (*http.Response, string) {
			t.Helper()
			return do(cookie, http.MethodPatch, member(name)+query, url.Values{"role": {role}})
		}
		roles := func() map[string]string {
			t.Helper()
			members, err := e.svc.Product.ListMembers(ctx, e.admin, e.product.ID)
			if err != nil {
				t.Fatal(err)
			}
			byID := map[string]string{}
			for _, m := range members {
				byID[m.UserID] = m.Role
			}
			out := map[string]string{"root": byID[e.admin.ID]}
			for name, id := range ids {
				out[name] = byID[id]
			}
			return out
		}
		want := func(name, role string) {
			t.Helper()
			if got := roles()[name]; got != role {
				t.Errorf("role of %s = %q, want %q", name, got, role)
			}
		}

		// The product's creator leaves, so that olga is the only owner.
		if err := e.svc.Product.RemoveMember(ctx, e.admin, e.product.ID, e.admin.ID); err != nil {
			t.Fatal(err)
		}

		// The last owner's row offers nothing, and the server refuses too.
		_, page := do(olga, http.MethodGet, team, nil)
		if strings.Contains(page, `id="member-role-`+ids["olga"]) || !strings.Contains(page, `id="member-role-`+ids["dev"]) {
			t.Error("the role select must be offered for all members but the last owner")
		}
		if resp, body := setRole(olga, "olga", model.RoleDeveloper, ""); resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "only owner") {
			t.Errorf("last owner steps down: status %d, body %s", resp.StatusCode, body)
		}
		if resp, _ := do(olga, http.MethodDelete, member("olga"), nil); resp.StatusCode != http.StatusUnprocessableEntity {
			t.Errorf("last owner leaves: status %d", resp.StatusCode)
		}
		want("olga", model.RoleOwner)

		// Others cannot appoint owners.
		if resp, _ := setRole(dev, "dev", model.RoleOwner, ""); resp.StatusCode < 400 {
			t.Errorf("developer made themselves an owner: status %d", resp.StatusCode)
		}
		want("dev", model.RoleDeveloper)

		// Appointing an owner keeps the view, and frees the first owner's row.
		// The view's role filter is not mistaken for the new role.
		resp, body := setRole(olga, "dev", model.RoleOwner, "?role=owner&sort=user&dir=desc")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("make dev an owner: status %d, body %s", resp.StatusCode, body)
		}
		want("dev", model.RoleOwner)
		want("olga", model.RoleOwner)
		for _, name := range []string{"olga", "dev"} {
			if !strings.Contains(body, `id="member-role-`+ids[name]) {
				t.Errorf("with two owners, the row of %s has no role select", name)
			}
		}
		if strings.Contains(body, "member-"+ids["tess"]) {
			t.Error("the response dropped the table's role filter")
		}

		// The new owner has the same rights: they add a third one.
		if resp, body := do(dev, http.MethodPost, team+"/members", url.Values{"user_id": {ids["nora"]}, "role": {model.RoleOwner}}); resp.StatusCode != http.StatusOK {
			t.Fatalf("co-owner adds an owner: status %d, body %s", resp.StatusCode, body)
		}
		want("nora", model.RoleOwner)

		// A transfer replaces only the owner who makes it.
		if resp, _ := do(outsider, http.MethodPost, team+"/transfer", url.Values{"new_owner_id": {ids["tess"]}}); resp.Header.Get("HX-Redirect") != team {
			t.Errorf("transfer: status %d, redirect %q", resp.StatusCode, resp.Header.Get("HX-Redirect"))
		}
		want("nora", model.RoleDeveloper)
		want("tess", model.RoleOwner)
		want("dev", model.RoleOwner)
		want("olga", model.RoleOwner)

		// Owners demote and remove each other, step down and leave.
		if resp, _ := setRole(dev, "tess", model.RoleTester, ""); resp.StatusCode != http.StatusOK || resp.Header.Get("HX-Redirect") != "" {
			t.Errorf("demote a co-owner: status %d", resp.StatusCode)
		}
		want("tess", model.RoleTester)
		if resp, _ := setRole(dev, "dev", model.RoleDeveloper, ""); resp.Header.Get("HX-Redirect") != team {
			t.Errorf("stepping down: status %d, redirect %q", resp.StatusCode, resp.Header.Get("HX-Redirect"))
		}
		want("dev", model.RoleDeveloper)
		if resp, _ := setRole(olga, "dev", model.RoleOwner, ""); resp.StatusCode != http.StatusOK {
			t.Errorf("appoint dev again: status %d", resp.StatusCode)
		}
		if resp, _ := do(olga, http.MethodDelete, member("olga"), nil); resp.Header.Get("HX-Redirect") != "/" {
			t.Errorf("leaving: status %d, redirect %q", resp.StatusCode, resp.Header.Get("HX-Redirect"))
		}
		want("olga", "")
		want("dev", model.RoleOwner)
	})
}

// TestTransferOwnershipByAdministrator checks that an administrator who is
// not an owner of the product appoints an owner without a role of their own
// being changed or a demotion being recorded (FR-177).
func TestTransferOwnershipByAdministrator(t *testing.T) {
	dbtest.Each(t, func(t *testing.T, driver string, db *sql.DB) {
		e := newAccountEnv(t, driver, db)
		ctx := context.Background()
		e.invite("olga", model.RoleOwner)
		e.invite("dev", model.RoleDeveloper)
		e.invite("tess", model.RoleTester)
		role := func(userID string) string {
			t.Helper()
			members, err := e.svc.Product.ListMembers(ctx, e.admin, e.product.ID)
			if err != nil {
				t.Fatal(err)
			}
			for _, m := range members {
				if m.UserID == userID {
					return m.Role
				}
			}
			return ""
		}
		transfer := func(username string) {
			t.Helper()
			u, err := e.st.User.GetByUsername(ctx, username)
			if err != nil {
				t.Fatal(err)
			}
			if err := e.svc.Product.TransferOwnership(ctx, e.admin, e.product.ID, u.ID); err != nil {
				t.Fatal(err)
			}
			if got := role(u.ID); got != model.RoleOwner {
				t.Errorf("role of %s = %q, want owner", username, got)
			}
		}

		// As a viewer in the product, then as no member at all.
		if err := e.svc.Product.UpdateMember(ctx, e.admin, e.product.ID, e.admin.ID, model.RoleViewer); err != nil {
			t.Fatal(err)
		}
		transfer("dev")
		if got := role(e.admin.ID); got != model.RoleViewer {
			t.Errorf("administrator's role = %q, want viewer", got)
		}
		if err := e.svc.Product.RemoveMember(ctx, e.admin, e.product.ID, e.admin.ID); err != nil {
			t.Fatal(err)
		}
		transfer("tess")
		if got := role(e.admin.ID); got != "" {
			t.Errorf("administrator's role = %q, want none", got)
		}

		entries, err := e.svc.Audit.ListByEntity(ctx, e.admin, e.product.ID, "product", e.product.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range entries {
			if a.FieldName == "role of user "+e.admin.ID && a.NewValue == model.RoleDeveloper {
				t.Errorf("a demotion that never happened was recorded: %s to %s", a.OldValue, a.NewValue)
			}
		}
	})
}
