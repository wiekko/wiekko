// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package router

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"wiekko.net/internal/access"
	"wiekko.net/internal/database/dbtest"
	"wiekko.net/internal/model"
	"wiekko.net/internal/service"
)

const (
	initialPassword = "Initial-Secret-1"
	ownPassword     = "My-Own-Secret-2"
)

// submit makes a request with a session (or a token) and a body: a form, or
// JSON for the API.
func (e adminRoleEnv) submit(cookie *http.Cookie, bearer, csrf, path string, fields map[string]string) (*http.Response, string) {
	e.t.Helper()
	form := url.Values{}
	for k, v := range fields {
		form.Set(k, v)
	}
	body, contentType := form.Encode(), "application/x-www-form-urlencoded"
	if strings.HasPrefix(path, "/api/") {
		b, err := json.Marshal(fields)
		if err != nil {
			e.t.Fatal(err)
		}
		body, contentType = string(b), "application/json"
	}
	r, err := http.NewRequest(http.MethodPost, e.srv.URL+path, strings.NewReader(body))
	if err != nil {
		e.t.Fatal(err)
	}
	r.Header.Set("Content-Type", contentType)
	if bearer != "" {
		r.Header.Set("Authorization", "Bearer "+bearer)
	} else if cookie != nil {
		r.AddCookie(cookie)
		r.Header.Set("X-CSRF-Token", csrf)
	}
	resp, err := e.client().Do(r)
	if err != nil {
		e.t.Fatal(err)
	}
	return resp, readBody(e.t, resp)
}

// signInPending signs in through the API with a password an administrator set.
func (e adminRoleEnv) signInPending(name, password string) (cookie *http.Cookie, csrf string) {
	e.t.Helper()
	resp, body := e.submit(nil, "", "", "/api/v1/auth/login", map[string]string{"username": name, "password": password})
	var answer struct {
		Data struct {
			CSRFToken string `json:"csrf_token"`
			User      struct {
				Required bool `json:"password_change_required"`
			} `json:"user"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(body), &answer); err != nil || resp.StatusCode != http.StatusOK {
		e.t.Fatalf("sign in as %s: %d %s", name, resp.StatusCode, body)
	}
	if !answer.Data.User.Required {
		e.t.Errorf("signing in as %s does not announce the password change: %s", name, body)
	}
	for _, c := range resp.Cookies() {
		if c.Name == "wiekko_session" {
			return c, answer.Data.CSRFToken
		}
	}
	e.t.Fatalf("no session cookie for %s", name)
	return nil, ""
}

// expectPending checks that the session reaches nothing but the password
// change; expectOpen that it is no longer held up.
func (e adminRoleEnv) expectPending(cookie *http.Cookie, csrf string) {
	e.t.Helper()
	for _, path := range []string{"/", "/user/profile", "/user/tokens", "/user/2fa/setup", "/products/new", "/events"} {
		if resp, _ := e.send(cookie, "", csrf, http.MethodGet, path); resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/user/password" {
			e.t.Errorf("GET %s while pending: status %d, location %q", path, resp.StatusCode, resp.Header.Get("Location"))
		}
	}
	for _, path := range []string{"/api/v1/products", "/api/v1/user/me/tokens", "/api/v1/user/me/totp"} {
		if resp, body := e.send(cookie, "", csrf, http.MethodGet, path); resp.StatusCode != http.StatusForbidden || !strings.Contains(body, "PASSWORD_CHANGE_REQUIRED") {
			e.t.Errorf("GET %s while pending: %d %s", path, resp.StatusCode, body)
		}
	}
	if resp, body := e.submit(cookie, "", csrf, "/api/v1/user/me/tokens", map[string]string{"name": "t"}); resp.StatusCode != http.StatusForbidden || !strings.Contains(body, "PASSWORD_CHANGE_REQUIRED") {
		e.t.Errorf("create a token while pending: %d %s", resp.StatusCode, body)
	}
	if resp, body := e.send(cookie, "", csrf, http.MethodGet, "/user/password"); resp.StatusCode != http.StatusOK || !strings.Contains(body, "Choose your own password") {
		e.t.Errorf("password page: status %d", resp.StatusCode)
	}
}

func (e adminRoleEnv) expectOpen(cookie *http.Cookie, csrf string) {
	e.t.Helper()
	for _, path := range []string{"/", "/api/v1/products"} {
		if resp, _ := e.send(cookie, "", csrf, http.MethodGet, path); resp.StatusCode != http.StatusOK {
			e.t.Errorf("GET %s after the change: status %d", path, resp.StatusCode)
		}
	}
}

// TestAdministratorCreatesUser covers creating accounts directly (FR-182): who
// may do it, what is refused, and what the new account can do.
func TestAdministratorCreatesUser(t *testing.T) {
	var logged bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logged, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })

	dbtest.Each(t, func(t *testing.T, driver string, db *sql.DB) {
		e := adminRoleEnv{newAccountEnv(t, driver, db), t}
		ctx := context.Background()
		// Neither switch matters: the administrator has decided already.
		e.setting("moderation_enabled", "true")
		e.setting("self_registration_enabled", "false")
		dev := e.invite("dev", model.RoleOwner)
		devCSRF := csrfToken(t, e.accountEnv, dev)
		root := e.signIn("root")
		rootCSRF := csrfToken(t, e.accountEnv, root)
		fields := func(name string) map[string]string {
			return map[string]string{
				"username": name, "email": name + "@example.com", "display_name": "New " + name,
				"password": initialPassword, "password_confirm": initialPassword,
			}
		}
		exists := func(name string) bool {
			_, err := e.st.User.GetByUsername(ctx, name)
			return err == nil
		}

		// Nobody but administrators.
		e.submit(dev, "", devCSRF, "/admin/users", fields("eve"))
		if resp, _ := e.submit(dev, "", devCSRF, "/api/v1/admin/users", fields("eve")); resp.StatusCode != http.StatusForbidden {
			t.Errorf("product owner creates a user: status %d", resp.StatusCode)
		}
		for _, path := range []string{"/admin/users", "/api/v1/admin/users"} {
			if resp, _ := e.submit(root, "", "", path, fields("eve")); resp.StatusCode != http.StatusForbidden {
				t.Errorf("POST %s without a CSRF token: status %d", path, resp.StatusCode)
			}
			e.submit(nil, "", "", path, fields("eve"))
		}
		if _, err := e.svc.User.AdminCreateUser(ctx, e.user("dev"), service.RegisterInput{Username: "eve", Email: "eve@example.com", Password: initialPassword}); !errors.Is(err, service.ErrForbidden) {
			t.Errorf("service call by an ordinary user: err = %v, want ErrForbidden", err)
		}
		mint := func(g access.Grants) string {
			t.Helper()
			res, err := e.svc.PAT.Create(ctx, e.admin, service.CreatePATInput{Name: "t", Grants: g, Password: goodPassword})
			if err != nil {
				t.Fatal(err)
			}
			return res.RawToken
		}
		for _, g := range []access.Grants{access.FullAccess(), {access.Admin: access.Read}} {
			if resp, _ := e.submit(nil, mint(g), "", "/api/v1/admin/users", fields("eve")); resp.StatusCode != http.StatusForbidden {
				t.Errorf("token with %v: status %d", g, resp.StatusCode)
			}
		}
		if exists("eve") {
			t.Fatal("eve was created")
		}

		// Mistakes are named, and the form does not echo the password.
		for _, tc := range []struct{ field, value, want string }{
			{"username", "DEV", service.ErrUsernameTaken.Error()},
			{"email", "Dev@Example.com", service.ErrEmailTaken.Error()},
			{"email", "not an address", "valid email address"},
			{"password", "Short1", "at least"},
		} {
			in := fields("eve")
			in[tc.field] = tc.value
			if tc.field == "password" {
				in["password_confirm"] = tc.value
			}
			if resp, body := e.submit(root, "", rootCSRF, "/api/v1/admin/users", in); resp.StatusCode != http.StatusBadRequest || !strings.Contains(body, tc.want) {
				t.Errorf("API with %s %q: %d %s", tc.field, tc.value, resp.StatusCode, body)
			}
			if resp, body := e.submit(root, "", rootCSRF, "/admin/users", in); resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, tc.want) || strings.Contains(body, in["password"]) {
				t.Errorf("page with %s %q: status %d", tc.field, tc.value, resp.StatusCode)
			}
		}
		in := fields("eve")
		in["password_confirm"] = "something else"
		if resp, body := e.submit(root, "", rootCSRF, "/admin/users", in); resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "do not match") {
			t.Errorf("mistyped confirmation: status %d", resp.StatusCode)
		}
		if exists("eve") {
			t.Fatal("eve was created")
		}

		// In the web UI, and with a token through the API.
		if resp, body := e.send(root, "", rootCSRF, http.MethodGet, "/admin/users/new"); resp.StatusCode != http.StatusOK || !strings.Contains(body, "Initial Password") {
			t.Errorf("create page: status %d", resp.StatusCode)
		}
		resp, _ := e.submit(root, "", rootCSRF, "/admin/users", fields("ann"))
		ann := e.user("ann")
		if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/admin/users/"+ann.ID {
			t.Errorf("create ann: status %d, location %q", resp.StatusCode, resp.Header.Get("Location"))
		}
		if _, body := e.send(root, "", rootCSRF, http.MethodGet, "/admin/users/"+ann.ID); !strings.Contains(body, "To be changed at next sign-in") {
			t.Error("the user page does not show the pending change")
		}
		resp, body := e.submit(nil, mint(access.Grants{access.Admin: access.Write}), "", "/api/v1/admin/users", fields("ben"))
		if resp.StatusCode != http.StatusCreated || !strings.Contains(body, `"password_change_required":true`) || strings.Contains(body, initialPassword) {
			t.Errorf("create ben: %d %s", resp.StatusCode, body)
		}
		for _, name := range []string{"ann", "ben"} {
			u := e.user(name)
			roles, err := e.st.ProductRole.ListByUserID(ctx, u.ID)
			if err != nil || len(roles) != 0 || u.IsAdmin || u.Status != model.UserStatusActive || u.DisplayName != "New "+name || u.Email != name+"@example.com" {
				t.Errorf("%s = %+v, roles %v, %v", name, u, roles, err)
			}
		}

		// First sign-in, in the web UI.
		cookie, csrf := e.signInPending("ann", initialPassword)
		e.expectPending(cookie, csrf)
		change := func(old, new, confirm string) (*http.Response, string) {
			return e.submit(cookie, "", csrf, "/user/password", map[string]string{"old_password": old, "new_password": new, "confirm_password": confirm})
		}
		for _, tc := range [][4]string{
			{initialPassword, initialPassword, initialPassword, service.ErrPasswordNotReplaced.Error()},
			{initialPassword, ownPassword, "other", "do not match"},
			{"wrong", ownPassword, ownPassword, "incorrect"},
			{initialPassword, "Short1", "Short1", "at least"},
		} {
			if resp, body := change(tc[0], tc[1], tc[2]); resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, tc[3]) {
				t.Errorf("change to %q: status %d, want %q", tc[1], resp.StatusCode, tc[3])
			}
		}
		e.expectPending(cookie, csrf)
		if resp, _ := change(initialPassword, ownPassword, ownPassword); resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/" {
			t.Errorf("change: status %d, location %q", resp.StatusCode, resp.Header.Get("Location"))
		}
		e.expectOpen(cookie, csrf)
		if resp, _ := e.send(cookie, "", csrf, http.MethodGet, "/user/password"); resp.Header.Get("Location") != "/user/profile" {
			t.Errorf("password page after the change leads to %q", resp.Header.Get("Location"))
		}

		// First sign-in, through the API.
		cookie, csrf = e.signInPending("ben", initialPassword)
		e.expectPending(cookie, csrf)
		if resp, body := e.submit(cookie, "", csrf, "/api/v1/user/me/password", map[string]string{"old_password": initialPassword, "new_password": initialPassword}); resp.StatusCode != http.StatusBadRequest || !strings.Contains(body, service.ErrPasswordNotReplaced.Error()) {
			t.Errorf("API change to the same password: %d %s", resp.StatusCode, body)
		}
		if resp, body := e.submit(cookie, "", csrf, "/api/v1/user/me/password", map[string]string{"old_password": initialPassword, "new_password": ownPassword}); resp.StatusCode != http.StatusOK {
			t.Errorf("API change: %d %s", resp.StatusCode, body)
		}
		e.expectOpen(cookie, csrf)

		entries, _, err := e.svc.Audit.AdminList(ctx, e.admin, service.AuditFilterInput{EntityType: service.AuditEntityUser}, 10, 0)
		if err != nil || len(entries) != 2 {
			t.Fatalf("audit entries: %d, %v; want one per account", len(entries), err)
		}
		for _, a := range entries {
			if a.Action != "create" || a.UserID != e.admin.ID || (a.EntityID != ann.ID && a.EntityID != e.user("ben").ID) || a.NewValue != "" || a.OldValue != "" {
				t.Errorf("audit entry %+v", a)
			}
		}
	})
	if out := logged.String(); !strings.Contains(out, "create user") || strings.Contains(out, initialPassword) || strings.Contains(out, ownPassword) {
		t.Error("the log lacks the action or contains a password")
	}
}

// TestAdministratorSetsTemporaryPassword: a password an administrator sets for
// someone else is to be replaced as well, their own is not (FR-182).
func TestAdministratorSetsTemporaryPassword(t *testing.T) {
	dbtest.Each(t, func(t *testing.T, driver string, db *sql.DB) {
		e := adminRoleEnv{newAccountEnv(t, driver, db), t}
		ctx := context.Background()
		e.invite("dev", model.RoleOwner)
		root := e.signIn("root")
		rootCSRF := csrfToken(t, e.accountEnv, root)
		pat, err := e.svc.PAT.Create(ctx, e.user("dev"), service.CreatePATInput{Name: "t", Grants: access.FullAccess(), Password: goodPassword})
		if err != nil {
			t.Fatal(err)
		}

		for _, base := range []string{"/admin/users/", "/api/v1/admin/users/"} {
			if resp, body := e.submit(root, "", rootCSRF, base+e.user("dev").ID+"/password", map[string]string{"password": initialPassword}); resp.StatusCode != http.StatusOK {
				t.Fatalf("set password via %s: %d %s", base, resp.StatusCode, body)
			}
			cookie, csrf := e.signInPending("dev", initialPassword)
			e.expectPending(cookie, csrf)
			// A token is a separate credential and keeps working.
			if resp, _ := e.send(nil, pat.RawToken, "", http.MethodGet, "/api/v1/products"); resp.StatusCode != http.StatusOK {
				t.Errorf("token while pending: status %d", resp.StatusCode)
			}
			if err := e.svc.User.ChangePassword(ctx, e.user("dev").ID, initialPassword, ownPassword, cookie.Value); err != nil {
				t.Fatal(err)
			}
			e.expectOpen(cookie, csrf)

			if resp, _ := e.submit(root, "", rootCSRF, base+e.admin.ID+"/password", map[string]string{"password": goodPassword}); resp.StatusCode != http.StatusOK {
				t.Fatalf("set own password via %s: status %d", base, resp.StatusCode)
			}
			if e.user("root").MustChangePassword {
				t.Error("administrators must not have to replace a password they set for themselves")
			}
			e.expectOpen(root, rootCSRF)
		}
	})
}

// TestTemporaryPasswordBeforeTwoFactor: the password change comes first, the
// required two-factor setup right after it (FR-182).
func TestTemporaryPasswordBeforeTwoFactor(t *testing.T) {
	dbtest.Each(t, func(t *testing.T, driver string, db *sql.DB) {
		e := adminRoleEnv{newAccountEnv(t, driver, db), t}
		ctx := context.Background()
		if _, err := e.svc.User.AdminCreateUser(ctx, e.admin, service.RegisterInput{Username: "ann", Email: "ann@example.com", Password: initialPassword}); err != nil {
			t.Fatal(err)
		}
		if err := e.svc.Setting.Update(ctx, map[string]string{service.SettingTwoFactorEnforced: "true"}); err != nil {
			t.Fatal(err)
		}
		cookie, csrf := e.signInPending("ann", initialPassword)
		e.expectPending(cookie, csrf)
		if err := e.svc.User.ChangePassword(ctx, e.user("ann").ID, initialPassword, ownPassword, cookie.Value); err != nil {
			t.Fatal(err)
		}
		if resp, _ := e.send(cookie, "", csrf, http.MethodGet, "/"); resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/user/2fa/setup" {
			t.Errorf("after the change: status %d, location %q, want the 2FA setup", resp.StatusCode, resp.Header.Get("Location"))
		}
	})
}

// TestPasswordResetEndsPendingChange: a reset link replaces the temporary
// password, too, but not with itself (FR-182).
func TestPasswordResetEndsPendingChange(t *testing.T) {
	dbtest.Each(t, func(t *testing.T, driver string, db *sql.DB) {
		sender := &pageSender{}
		e := adminRoleEnv{newAccountEnvWithMail(t, driver, db, sender), t}
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		go e.svc.Mail.Run(ctx)
		if _, err := e.svc.User.AdminCreateUser(ctx, e.admin, service.RegisterInput{Username: "ann", Email: "ann@example.com", Password: initialPassword}); err != nil {
			t.Fatal(err)
		}
		if n := sender.count(); n != 0 {
			t.Errorf("creating the account sent %d emails", n)
		}
		e.post("/forgot-password", url.Values{"identifier": {"ann"}})
		m := resetLink.FindStringSubmatch(sender.waitFor(t, 1)[0].Text)
		if m == nil {
			t.Fatal("no reset link")
		}
		// The link opens in the browser that is held up, too.
		cookie, csrf := e.signInPending("ann", initialPassword)
		if resp, _ := e.send(cookie, "", csrf, http.MethodGet, m[1]); resp.StatusCode != http.StatusOK {
			t.Errorf("reset page while pending: status %d", resp.StatusCode)
		}
		reset := func(password string) (*http.Response, string) {
			return e.post(m[1], url.Values{"password": {password}, "password_confirm": {password}})
		}
		if resp, body := reset(initialPassword); resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, service.ErrPasswordNotReplaced.Error()) {
			t.Errorf("reset to the initial password: status %d", resp.StatusCode)
		}
		if resp, _ := reset(ownPassword); resp.StatusCode != http.StatusOK {
			t.Errorf("reset: status %d", resp.StatusCode)
		}
		if e.user("ann").MustChangePassword {
			t.Error("the change is still pending after the reset")
		}
	})
}
