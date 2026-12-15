// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package router

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"wiekko.net/internal/database/dbtest"
	"wiekko.net/internal/model"
	"wiekko.net/internal/service"
)

// TestProductKeepsActiveOwner checks that a product is not left without an
// owner who can sign in (DF-14): owners with an inactive account do not count
// when another one gives up the role, users cannot delete their account while
// a product depends on it, and administrators, who can, are warned.
func TestProductKeepsActiveOwner(t *testing.T) {
	dbtest.Each(t, func(t *testing.T, driver string, db *sql.DB) {
		e := newAccountEnv(t, driver, db)
		ctx := context.Background()
		pid := e.product.ID
		olgaCookie := e.invite("olga", model.RoleOwner)
		e.invite("otto", model.RoleOwner)
		e.invite("dev", model.RoleDeveloper)
		must := func(err error) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
		}
		user := func(name string) *model.User {
			t.Helper()
			u, err := e.st.User.GetByUsername(ctx, name)
			must(err)
			return u
		}
		olga, otto, dev := user("olga"), user("otto"), user("dev")
		resp, _ := e.post("/login", url.Values{"username": {"root"}, "password": {goodPassword}})
		var admin *http.Cookie
		for _, c := range resp.Cookies() {
			if c.Name == "wiekko_session" && c.Value != "" {
				admin = c
			}
		}
		if admin == nil {
			t.Fatal("no session cookie")
		}
		do := func(cookie *http.Cookie, method, path string) (int, string) {
			t.Helper()
			r, err := http.NewRequest(method, e.srv.URL+path, nil)
			must(err)
			r.AddCookie(cookie)
			r.Header.Set("X-CSRF-Token", csrfToken(t, e, cookie))
			resp, err := e.client().Do(r)
			must(err)
			return resp.StatusCode, readBody(t, resp)
		}
		// names reads the product names in a field of an API response.
		names := func(body, field string) string {
			t.Helper()
			var out struct {
				Data map[string]json.RawMessage `json:"data"`
			}
			must(json.Unmarshal([]byte(body), &out))
			var refs []struct{ Name string }
			must(json.Unmarshal(out.Data[field], &refs))
			var list []string
			for _, r := range refs {
				list = append(list, r.Name)
			}
			return strings.Join(list, ",")
		}

		// olga and otto own the product; the administrator leaves it.
		must(e.svc.Product.RemoveMember(ctx, e.admin, pid, e.admin.ID))
		if _, body := do(olgaCookie, http.MethodGet, "/user/profile"); !strings.Contains(body, "/user/profile/delete") {
			t.Error("a co-owner is not offered to delete their account")
		}
		if _, body := do(admin, http.MethodGet, "/api/v1/admin/users/"+olga.ID); names(body, "sole_owner_of") != "" {
			t.Errorf("co-owner reported as the sole owner: %s", body)
		}

		// With otto locked or awaiting deletion, olga is the last active owner.
		for _, status := range []string{model.UserStatusLocked, model.UserStatusDeletionRequested} {
			must(e.st.User.UpdateStatus(ctx, otto.ID, status))
			if err := e.svc.Product.UpdateMember(ctx, olga, pid, olga.ID, model.RoleDeveloper); !errors.Is(err, service.ErrLastOwner) {
				t.Errorf("other owner %s, step down: err = %v, want ErrLastOwner", status, err)
			}
			if err := e.svc.Product.RemoveMember(ctx, olga, pid, olga.ID); !errors.Is(err, service.ErrLastOwner) {
				t.Errorf("other owner %s, leave: err = %v, want ErrLastOwner", status, err)
			}
			if err := e.svc.Product.TransferOwnership(ctx, olga, pid, otto.ID); !errors.Is(err, service.ErrNewOwnerInactive) {
				t.Errorf("transfer to an owner who is %s: err = %v, want ErrNewOwnerInactive", status, err)
			}
			var sole *service.SoleOwnerError
			if err := e.svc.User.RequestDeletion(ctx, olga.ID, goodPassword); !errors.As(err, &sole) || !strings.Contains(err.Error(), "“Aviary”") {
				t.Errorf("other owner %s, delete own account: err = %v, want SoleOwnerError", status, err)
			}
		}
		if _, body := do(olgaCookie, http.MethodGet, "/user/profile"); strings.Contains(body, "/user/profile/delete") || !strings.Contains(body, "/products/"+pid+"/team") {
			t.Error("the profile page must name the product instead of offering the deletion")
		}
		if _, body := do(olgaCookie, http.MethodGet, "/products/"+pid+"/team"); strings.Contains(body, `id="member-role-`+olga.ID) ||
			!strings.Contains(body, `id="member-role-`+otto.ID) || !strings.Contains(body, "Account inactive") {
			t.Error("the team page must protect the last active owner and mark the inactive one")
		}

		// The inactive owner can be removed: an active one remains.
		must(e.svc.Product.RemoveMember(ctx, olga, pid, otto.ID))

		// Administrators see the warning and can lock and delete regardless.
		if _, body := do(admin, http.MethodGet, "/admin/users/"+olga.ID); !strings.Contains(body, "only active owner") || !strings.Contains(body, "No active owner will be left for “Aviary”") {
			t.Error("the user page does not warn about the product")
		}
		if status, body := do(admin, http.MethodPost, "/api/v1/admin/users/"+olga.ID+"/lock"); status != http.StatusOK || names(body, "products_without_owner") != "Aviary" {
			t.Errorf("lock: status %d, body %s", status, body)
		}
		if _, body := do(admin, http.MethodGet, "/admin/users/"+olga.ID); !strings.Contains(body, "have no active owner") {
			t.Error("the user page does not say that the product has no active owner")
		}
		if status, body := do(admin, http.MethodDelete, "/api/v1/admin/users/"+olga.ID); status != http.StatusOK || names(body, "products_without_owner") != "Aviary" {
			t.Errorf("delete: status %d, body %s", status, body)
		}

		// An administrator repairs the product, and members are not affected.
		must(e.svc.Product.UpdateMember(ctx, e.admin, pid, dev.ID, model.RoleOwner))
		must(e.svc.Product.AddMember(ctx, dev, pid, e.admin.ID, model.RoleOwner))
		must(e.svc.User.RequestDeletion(ctx, dev.ID, goodPassword))
	})
}

// TestSoleOwnerErrorFitsToast: htmx-errors.js shows texts of up to 200
// characters, so long or many product names must not exceed that.
func TestSoleOwnerErrorFitsToast(t *testing.T) {
	long := &model.Product{Name: strings.Repeat("ä", 300)}
	for _, products := range [][]*model.Product{{long}, {long, long}, {long, long, long, long}} {
		if msg := (&service.SoleOwnerError{Products: products}).Error(); len([]rune(msg)) > 200 {
			t.Errorf("%d characters: %s", len([]rune(msg)), msg)
		}
	}
}
