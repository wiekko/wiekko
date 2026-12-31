// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package router

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"

	"wiekko.net/internal/access"
	"wiekko.net/internal/database/dbtest"
	"wiekko.net/internal/model"
	"wiekko.net/internal/service"
)

// adminRoleEnv drives the administrator role (FR-181) over HTTP.
type adminRoleEnv struct {
	*accountEnv
	t *testing.T
}

func (e adminRoleEnv) user(name string) *model.User {
	e.t.Helper()
	u, err := e.st.User.GetByUsername(context.Background(), name)
	if err != nil {
		e.t.Fatal(err)
	}
	return u
}

func (e adminRoleEnv) signIn(name string) *http.Cookie {
	e.t.Helper()
	resp, _ := e.post("/login", url.Values{"username": {name}, "password": {goodPassword}})
	for _, c := range resp.Cookies() {
		if c.Name == "wiekko_session" && c.Value != "" {
			return c
		}
	}
	e.t.Fatalf("no session cookie for %s", name)
	return nil
}

// send makes a request with a session, or with a token if bearer is set.
func (e adminRoleEnv) send(cookie *http.Cookie, bearer, csrf, method, path string) (*http.Response, string) {
	e.t.Helper()
	r, err := http.NewRequest(method, e.srv.URL+path, nil)
	if err != nil {
		e.t.Fatal(err)
	}
	if bearer != "" {
		r.Header.Set("Authorization", "Bearer "+bearer)
	} else {
		r.AddCookie(cookie)
		r.Header.Set("X-CSRF-Token", csrf)
	}
	resp, err := e.client().Do(r)
	if err != nil {
		e.t.Fatal(err)
	}
	return resp, readBody(e.t, resp)
}

// TestAdministratorRole covers granting and withdrawing the role: who may do
// it, that it takes effect at once for sessions and tokens, and that the
// audit trail names both users.
func TestAdministratorRole(t *testing.T) {
	dbtest.Each(t, func(t *testing.T, driver string, db *sql.DB) {
		e := adminRoleEnv{newAccountEnv(t, driver, db), t}
		ctx := context.Background()
		depCookie := e.invite("dep", model.RoleViewer)
		devCookie := e.invite("dev", model.RoleOwner)
		dep, dev := e.user("dep"), e.user("dev")
		root := e.signIn("root")
		rootCSRF, depCSRF, devCSRF := csrfToken(t, e.accountEnv, root), csrfToken(t, e.accountEnv, depCookie), csrfToken(t, e.accountEnv, devCookie)
		api := "/api/v1/admin/users/"

		// Neither an owner nor a request without a CSRF token gets through.
		if resp, _ := e.send(devCookie, "", devCSRF, http.MethodPost, api+dev.ID+"/grant-admin"); resp.StatusCode != http.StatusForbidden {
			t.Errorf("product owner promotes themselves (API): status %d", resp.StatusCode)
		}
		e.send(devCookie, "", devCSRF, http.MethodPost, "/admin/users/"+dev.ID+"/grant-admin")
		for _, path := range []string{api + dev.ID + "/grant-admin", "/admin/users/" + dev.ID + "/grant-admin"} {
			if resp, _ := e.send(root, "", "", http.MethodPost, path); resp.StatusCode != http.StatusForbidden {
				t.Errorf("POST %s without a CSRF token: status %d", path, resp.StatusCode)
			}
		}
		if _, err := e.svc.User.AdminSetAdmin(ctx, dev, dev.ID, true); !errors.Is(err, service.ErrForbidden) {
			t.Errorf("service call by an ordinary user: err = %v, want ErrForbidden", err)
		}
		if e.user("dev").IsAdmin {
			t.Fatal("dev became an administrator")
		}

		// Invitations cannot carry the role.
		for _, in := range [][2]string{{"", "admin"}, {"", "administrator"}, {e.product.ID, "admin"}, {e.product.ID, "administrator"}} {
			if _, err := e.svc.Invitation.Create(ctx, e.admin, "new@example.com", in[0], in[1]); err == nil {
				t.Errorf("invitation with product %q and role %q was accepted", in[0], in[1])
			}
		}

		// An administrator's token needs the admin scope.
		mint := func(u *model.User, g access.Grants) string {
			t.Helper()
			res, err := e.svc.PAT.Create(ctx, u, service.CreatePATInput{Name: "t", Grants: g, Password: goodPassword})
			if err != nil {
				t.Fatal(err)
			}
			return res.RawToken
		}
		for _, g := range []access.Grants{access.FullAccess(), {access.Admin: access.Read}} {
			if resp, _ := e.send(nil, mint(e.admin, g), "", http.MethodPost, api+dep.ID+"/grant-admin"); resp.StatusCode != http.StatusForbidden {
				t.Errorf("token with %v: status %d", g, resp.StatusCode)
			}
		}

		// Only active accounts qualify, and an unknown user is a 404.
		if err := e.svc.User.AdminLockUser(ctx, dep.ID); err != nil {
			t.Fatal(err)
		}
		if resp, body := e.send(root, "", rootCSRF, http.MethodPost, api+dep.ID+"/grant-admin"); resp.StatusCode != http.StatusBadRequest || !strings.Contains(body, "active account") {
			t.Errorf("promote a locked user: %d %s", resp.StatusCode, body)
		}
		if _, body := e.send(root, "", rootCSRF, http.MethodGet, "/admin/users/"+dep.ID); strings.Contains(body, "/grant-admin") {
			t.Error("the page offers to promote a locked user")
		}
		if err := e.svc.User.AdminUnlockUser(ctx, dep.ID); err != nil {
			t.Fatal(err)
		}
		if resp, _ := e.send(root, "", rootCSRF, http.MethodPost, api+"00000000-0000-0000-0000-000000000000/grant-admin"); resp.StatusCode != http.StatusNotFound {
			t.Errorf("promote an unknown user: status %d", resp.StatusCode)
		}

		// The only administrator cannot give up the role, and is told why.
		if _, body := e.send(root, "", rootCSRF, http.MethodGet, "/admin/users/"+e.admin.ID); strings.Contains(body, "/withdraw-admin") || !strings.Contains(body, "only active administrator") {
			t.Error("the page of the only administrator must explain instead of offering the withdrawal")
		}
		if _, body := e.send(root, "", rootCSRF, http.MethodPost, "/admin/users/"+e.admin.ID+"/withdraw-admin"); !strings.Contains(body, service.ErrLastAdmin.Error()) {
			t.Errorf("withdraw from the only administrator (page): %s", body)
		}
		if resp, body := e.send(root, "", rootCSRF, http.MethodPost, api+e.admin.ID+"/withdraw-admin"); resp.StatusCode != http.StatusBadRequest || !strings.Contains(body, service.ErrLastAdmin.Error()) {
			t.Errorf("withdraw from the only administrator (API): %d %s", resp.StatusCode, body)
		}

		// Grant in the web UI. dep's open session gets the rights at once.
		if resp, _ := e.send(depCookie, "", depCSRF, http.MethodGet, "/admin/users"); resp.StatusCode != http.StatusSeeOther {
			t.Errorf("admin page before the promotion: status %d", resp.StatusCode)
		}
		if _, body := e.send(root, "", rootCSRF, http.MethodGet, "/admin/users/"+dep.ID); !strings.Contains(body, "/grant-admin") || !strings.Contains(body, "full access to all products, users and settings") {
			t.Error("the page does not offer the promotion with its consequences")
		}
		if resp, _ := e.send(root, "", rootCSRF, http.MethodPost, "/admin/users/"+dep.ID+"/grant-admin"); resp.StatusCode != http.StatusOK || resp.Header.Get("HX-Refresh") != "true" {
			t.Errorf("grant: status %d, HX-Refresh %q", resp.StatusCode, resp.Header.Get("HX-Refresh"))
		}
		if resp, _ := e.send(depCookie, "", depCSRF, http.MethodGet, "/admin/users"); resp.StatusCode != http.StatusOK {
			t.Errorf("admin page after the promotion: status %d", resp.StatusCode)
		}
		token := mint(e.user("dep"), access.Grants{access.Admin: access.Write})
		// Granting again changes nothing and leaves no second entry.
		if resp, body := e.send(nil, token, "", http.MethodPost, api+dep.ID+"/grant-admin"); resp.StatusCode != http.StatusOK || !strings.Contains(body, `"changed":false`) {
			t.Errorf("grant twice: %d %s", resp.StatusCode, body)
		}

		// Withdraw: session and token lose the rights, the product role stays.
		if resp, body := e.send(root, "", rootCSRF, http.MethodPost, api+dep.ID+"/withdraw-admin"); resp.StatusCode != http.StatusOK || !strings.Contains(body, `"is_admin":false`) {
			t.Errorf("withdraw: %d %s", resp.StatusCode, body)
		}
		if resp, _ := e.send(depCookie, "", depCSRF, http.MethodGet, "/admin/users"); resp.StatusCode != http.StatusSeeOther {
			t.Errorf("admin page after the withdrawal: status %d", resp.StatusCode)
		}
		if resp, _ := e.send(nil, token, "", http.MethodGet, "/api/v1/admin/users"); resp.StatusCode != http.StatusForbidden {
			t.Errorf("admin token after the withdrawal: status %d", resp.StatusCode)
		}
		if role, err := e.st.ProductRole.GetByUserAndProduct(ctx, dep.ID, e.product.ID); err != nil || role.Role != model.RoleViewer {
			t.Errorf("product role after the withdrawal: %+v, %v", role, err)
		}

		entries, _, err := e.svc.Audit.AdminList(ctx, e.admin, service.AuditFilterInput{EntityType: service.AuditEntityUser}, 10, 0)
		if err != nil {
			t.Fatal(err)
		}
		count := map[string]int{}
		for _, a := range entries {
			count[a.Action]++
			if a.EntityID != dep.ID || a.UserID != e.admin.ID || a.ProductID != "" {
				t.Errorf("audit entry %+v, want dep changed by root", a)
			}
		}
		if len(entries) != 2 || count[service.AuditActionGrantAdmin] != 1 || count[service.AuditActionWithdrawAdmin] != 1 {
			t.Errorf("audit entries: %v, want one grant and one withdrawal", count)
		}
		if _, body := e.send(root, "", rootCSRF, http.MethodGet, "/admin/audit?entity_type=user"); !strings.Contains(body, `href="/admin/users/`+dep.ID) {
			t.Error("the audit page does not link to the user")
		}

		// Giving up one's own role leads out of the administration.
		if _, err := e.svc.User.AdminSetAdmin(ctx, e.admin, dep.ID, true); err != nil {
			t.Fatal(err)
		}
		if resp, _ := e.send(root, "", rootCSRF, http.MethodPost, "/admin/users/"+e.admin.ID+"/withdraw-admin"); resp.Header.Get("HX-Redirect") != "/" {
			t.Errorf("own withdrawal: status %d, HX-Redirect %q", resp.StatusCode, resp.Header.Get("HX-Redirect"))
		}
		if e.user("root").IsAdmin {
			t.Error("root is still an administrator")
		}
	})
}

// TestAdministratorsDemoteEachOther: of two administrators who withdraw each
// other's role at the same time, one keeps it.
func TestAdministratorsDemoteEachOther(t *testing.T) {
	dbtest.Each(t, func(t *testing.T, driver string, db *sql.DB) {
		e := adminRoleEnv{newAccountEnv(t, driver, db), t}
		ctx := context.Background()
		e.invite("dep", model.RoleViewer)
		for range 10 {
			root, dep := e.user("root"), e.user("dep")
			for _, u := range []*model.User{root, dep} {
				if err := e.st.User.UpdateAdmin(ctx, u.ID, true); err != nil {
					t.Fatal(err)
				}
				u.IsAdmin = true
			}
			var wg sync.WaitGroup
			errs := make([]error, 2)
			for i, pair := range [][2]*model.User{{root, dep}, {dep, root}} {
				wg.Go(func() { _, errs[i] = e.svc.User.AdminSetAdmin(ctx, pair[0], pair[1].ID, false) })
			}
			wg.Wait()
			if (errs[0] == nil) == (errs[1] == nil) || !errors.Is(errors.Join(errs...), service.ErrLastAdmin) {
				t.Fatalf("errors = %v, want exactly one ErrLastAdmin", errs)
			}
			if e.user("root").IsAdmin == e.user("dep").IsAdmin {
				t.Fatal("want exactly one administrator left")
			}
		}
	})
}

// TestAdministratorRoleTwoFactor: the 2FA rule for administrators covers a
// user from the moment of the promotion.
func TestAdministratorRoleTwoFactor(t *testing.T) {
	dbtest.Each(t, func(t *testing.T, driver string, db *sql.DB) {
		e := adminRoleEnv{newAccountEnv(t, driver, db), t}
		cookie := e.invite("dep", model.RoleViewer)
		csrf := csrfToken(t, e.accountEnv, cookie)
		if err := e.svc.Setting.Update(context.Background(), map[string]string{"2fa_enforced_admins": "true"}); err != nil {
			t.Fatal(err)
		}
		if resp, _ := e.send(cookie, "", csrf, http.MethodGet, "/"); resp.StatusCode != http.StatusOK {
			t.Fatalf("before the promotion: status %d", resp.StatusCode)
		}
		if _, err := e.svc.User.AdminSetAdmin(context.Background(), e.admin, e.user("dep").ID, true); err != nil {
			t.Fatal(err)
		}
		if resp, _ := e.send(cookie, "", csrf, http.MethodGet, "/"); resp.StatusCode != http.StatusSeeOther || !strings.Contains(resp.Header.Get("Location"), "2fa") {
			t.Errorf("after the promotion: status %d, location %q, want the 2FA setup", resp.StatusCode, resp.Header.Get("Location"))
		}
		if resp, body := e.send(cookie, "", csrf, http.MethodGet, "/api/v1/admin/users"); resp.StatusCode != http.StatusForbidden || !strings.Contains(body, "TOTP_SETUP_REQUIRED") {
			t.Errorf("API after the promotion: %d %s", resp.StatusCode, body)
		}
	})
}
