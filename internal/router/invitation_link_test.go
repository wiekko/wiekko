// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package router

import (
	"context"
	"database/sql"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"wiekko.net/internal/database/dbtest"
	"wiekko.net/internal/model"
	"wiekko.net/internal/service"
)

var acceptLink = regexp.MustCompile(`/accept-invite/([0-9a-f]{64})`)

// TestInvitationForms: both places that invite say how an invitation reaches
// the person, with and without mail, and show the link to copy (DF-183).
func TestInvitationForms(t *testing.T) {
	dbtest.Each(t, func(t *testing.T, driver string, db *sql.DB) {
		plain := adminRoleEnv{newAccountEnv(t, driver, db), t}
		root := plain.signIn("root")
		csrf := csrfToken(t, plain.accountEnv, root)
		team := "/products/" + plain.product.ID + "/team"
		for page, action := range map[string]string{"/admin/invitations": "/admin/invitations", team: team + "/invite"} {
			_, body := plain.send(root, "", csrf, http.MethodGet, page)
			if !strings.Contains(body, "This server sends no email") || !strings.Contains(body, "Create Link") || strings.Contains(body, "Send Invitation") {
				t.Errorf("%s without mail does not say that it creates a link", page)
			}
			if strings.Contains(body, "failed sanitization") || !strings.Contains(body, "this.elements.email.value") {
				t.Errorf("%s does not empty the address after an invitation", page)
			}
			resp, body := plain.submit(root, "", csrf, action, map[string]string{"email": "new@example.com", "role": model.RoleTester, "delivery": "link"})
			if resp.Header.Get("HX-Trigger") != "invitationChanged" || !acceptLink.MatchString(body) || !strings.Contains(body, `onclick="copyCommand(this)"`) || !strings.Contains(body, "not shown again") {
				t.Errorf("POST %s: %q %s", action, resp.Header.Get("HX-Trigger"), body)
			}
			resp, body = plain.submit(root, "", csrf, action, map[string]string{"email": "nonsense", "role": model.RoleTester})
			if resp.Header.Get("HX-Trigger") != "" || !strings.Contains(body, "valid email address") {
				t.Errorf("POST %s with a bad address: %s", action, body)
			}
		}
	})
}

// TestInvitationFormsWithMail: with mail, both forms offer the choice.
func TestInvitationFormsWithMail(t *testing.T) {
	dbtest.Each(t, func(t *testing.T, driver string, db *sql.DB) {
		e := adminRoleEnv{newAccountEnvWithMail(t, driver, db, &pageSender{}), t}
		root := e.signIn("root")
		csrf := csrfToken(t, e.accountEnv, root)
		for _, page := range []string{"/admin/invitations", "/products/" + e.product.ID + "/team"} {
			_, body := e.send(root, "", csrf, http.MethodGet, page)
			if strings.Contains(body, "This server sends no email") || !strings.Contains(body, "Create Link") || !strings.Contains(body, "Send Invitation") {
				t.Errorf("%s with mail does not offer both", page)
			}
		}
	})
}

// TestInvitationNewLink: a pending invitation gets a new link that replaces
// the old one, from those who may invite, and from nobody else (DF-183).
func TestInvitationNewLink(t *testing.T) {
	dbtest.Each(t, func(t *testing.T, driver string, db *sql.DB) {
		e := adminRoleEnv{newAccountEnv(t, driver, db), t}
		ctx := context.Background()
		owner, dev := e.invite("olga", model.RoleOwner), e.invite("dev", model.RoleDeveloper)
		ownerCSRF, devCSRF := csrfToken(t, e.accountEnv, owner), csrfToken(t, e.accountEnv, dev)
		root := e.signIn("root")
		rootCSRF := csrfToken(t, e.accountEnv, root)
		other, err := e.svc.Product.Create(ctx, e.admin, service.CreateProductInput{Name: "Other"})
		if err != nil {
			t.Fatal(err)
		}
		create := func(email, product, role string) *service.CreateInvitationResult {
			t.Helper()
			res, err := e.svc.Invitation.Create(ctx, e.admin, email, product, role)
			if err != nil {
				t.Fatal(err)
			}
			return res
		}
		own := create("new@example.com", e.product.ID, model.RoleTester)
		foreign := create("foreign@example.com", other.ID, model.RoleTester)
		general := create("general@example.com", "", "")
		valid := func(token string) bool {
			_, err := e.svc.User.LookupInvitation(ctx, token)
			return err == nil
		}
		page := "/products/" + e.product.ID + "/team/invitations"
		api := "/api/v1/products/" + e.product.ID + "/invitations"

		// Not for members below owner, nor for invitations elsewhere.
		for _, tc := range []struct {
			cookie *http.Cookie
			csrf   string
			id     string
			status int
		}{
			{dev, devCSRF, own.Invitation.ID, http.StatusForbidden},
			{owner, ownerCSRF, foreign.Invitation.ID, http.StatusNotFound},
			{owner, ownerCSRF, general.Invitation.ID, http.StatusNotFound},
			{owner, ownerCSRF, "nonsense", http.StatusNotFound},
			{owner, "", own.Invitation.ID, http.StatusForbidden},
		} {
			if resp, _ := e.send(tc.cookie, "", tc.csrf, http.MethodPost, api+"/"+tc.id+"/link"); resp.StatusCode != tc.status {
				t.Errorf("API new link for %s: status %d, want %d", tc.id, resp.StatusCode, tc.status)
			}
			if _, body := e.send(tc.cookie, "", tc.csrf, http.MethodPost, page+"/"+tc.id+"/link"); acceptLink.MatchString(body) {
				t.Errorf("page gave out a link for %s", tc.id)
			}
		}
		if resp, _ := e.send(owner, "", ownerCSRF, http.MethodPost, "/api/v1/admin/invitations/"+general.Invitation.ID+"/link"); resp.StatusCode != http.StatusForbidden {
			t.Errorf("owner on the administrators' endpoint: status %d", resp.StatusCode)
		}
		for _, path := range []string{page, api} {
			if resp, _ := e.send(dev, "", devCSRF, http.MethodGet, path); resp.StatusCode != http.StatusForbidden {
				t.Errorf("developer lists invitations at %s: status %d", path, resp.StatusCode)
			}
			if _, body := e.send(owner, "", ownerCSRF, http.MethodGet, path); !strings.Contains(body, "new@example.com") || strings.Contains(body, "foreign@") || strings.Contains(body, "general@") || strings.Contains(body, "olga@") {
				t.Errorf("pending invitations at %s: %s", path, body)
			}
		}
		if !valid(own.RawToken) || !valid(foreign.RawToken) || !valid(general.RawToken) {
			t.Fatal("a refused request invalidated a link")
		}

		// An expired invitation comes back to life with the new link.
		expired := time.Now().UTC().Add(-time.Hour).Format(time.RFC3339)
		if err := e.st.Invitation.ReplaceToken(ctx, own.Invitation.ID, own.Invitation.TokenHash, expired); err != nil {
			t.Fatal(err)
		}
		if _, body := e.send(owner, "", ownerCSRF, http.MethodGet, page); !strings.Contains(body, "link expired on") {
			t.Errorf("the list does not show the expiry: %s", body)
		}
		old := own.RawToken
		for _, tc := range []struct {
			cookie     *http.Cookie
			csrf, path string
		}{
			{owner, ownerCSRF, page + "/" + own.Invitation.ID + "/link"},
			{owner, ownerCSRF, api + "/" + own.Invitation.ID + "/link"},
			{root, rootCSRF, "/admin/invitations/" + own.Invitation.ID + "/link"},
			{root, rootCSRF, "/api/v1/admin/invitations/" + own.Invitation.ID + "/link"},
		} {
			resp, body := e.send(tc.cookie, "", tc.csrf, http.MethodPost, tc.path)
			m := acceptLink.FindStringSubmatch(body)
			if resp.StatusCode != http.StatusOK || m == nil {
				t.Fatalf("POST %s: %d %s", tc.path, resp.StatusCode, body)
			}
			if valid(old) || !valid(m[1]) {
				t.Errorf("POST %s: old link valid %v, new link valid %v", tc.path, valid(old), valid(m[1]))
			}
			old = m[1]
		}

		// The new link carries the invited role; once used, there is no other.
		u, err := e.svc.User.AcceptInvitation(ctx, old, service.RegisterInput{Username: "new", Password: goodPassword})
		if err != nil {
			t.Fatal(err)
		}
		if role, err := e.st.ProductRole.GetByUserAndProduct(ctx, u.ID, e.product.ID); err != nil || role.Role != model.RoleTester {
			t.Errorf("role = %+v, %v", role, err)
		}
		if resp, body := e.send(root, "", rootCSRF, http.MethodPost, "/api/v1/admin/invitations/"+own.Invitation.ID+"/link"); resp.StatusCode != http.StatusBadRequest || !strings.Contains(body, "already accepted") {
			t.Errorf("new link for an accepted invitation: %d %s", resp.StatusCode, body)
		}
	})
}
