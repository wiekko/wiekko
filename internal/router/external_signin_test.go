// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package router

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"wiekko.net/internal/access"
	"wiekko.net/internal/auth/oidc"
	"wiekko.net/internal/auth/oidc/oidctest"
	"wiekko.net/internal/auth/totp"
	"wiekko.net/internal/config"
	"wiekko.net/internal/database/dbtest"
	"wiekko.net/internal/model"
	"wiekko.net/internal/service"
)

// externalEnv is a server with an external sign-in provider (FR-184).
type externalEnv struct {
	adminRoleEnv
	idp *oidctest.Provider
}

func newExternalEnv(t *testing.T, driver string, db *sql.DB, secondFactor bool) externalEnv {
	t.Helper()
	idp := oidctest.New(t)
	cfg := idp.Config()
	cfg.SecondFactor = secondFactor
	e := newAccountEnvWithConfig(t, driver, db, nil, func(c *config.Config) { c.OIDC = cfg })
	provider, err := oidc.New(cfg, e.srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	e.svc.External.UseProvider(provider)
	return externalEnv{adminRoleEnv{e, t}, idp}
}

// browser keeps cookies by name, and leaves the session cookie at home where a
// real browser would: on the way back from another site (SameSite=Strict).
type browser struct {
	e       externalEnv
	cookies map[string]*http.Cookie
}

func (e externalEnv) browser(cookies ...*http.Cookie) *browser {
	b := &browser{e: e, cookies: map[string]*http.Cookie{}}
	for _, c := range cookies {
		b.cookies[c.Name] = c
	}
	return b
}

func (b *browser) do(method, path string, form url.Values, crossSite bool) (*http.Response, string) {
	b.e.t.Helper()
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	r, err := http.NewRequest(method, b.e.srv.URL+path, body)
	if err != nil {
		b.e.t.Fatal(err)
	}
	if form != nil {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	for _, c := range b.cookies {
		if !crossSite || c.SameSite == http.SameSiteLaxMode {
			r.AddCookie(c)
		}
	}
	if s := b.cookies["wiekko_session"]; s != nil && !crossSite {
		if _, csrf, err := b.e.svc.Auth.ValidateSession(context.Background(), s.Value); err == nil {
			r.Header.Set("X-CSRF-Token", csrf)
		}
	}
	resp, err := b.e.client().Do(r)
	if err != nil {
		b.e.t.Fatal(err)
	}
	for _, c := range resp.Cookies() {
		if c.MaxAge < 0 {
			delete(b.cookies, c.Name)
		} else {
			b.cookies[c.Name] = c
		}
	}
	return resp, readBody(b.e.t, resp)
}

func (b *browser) get(path string) (*http.Response, string) { return b.do("GET", path, nil, false) }
func (b *browser) post(path string, form url.Values) (*http.Response, string) {
	return b.do("POST", path, form, false)
}

// leave starts a trip and returns the address the provider sends back to,
// without going there yet.
func (b *browser) leave(path string) string {
	b.e.t.Helper()
	resp, body := b.get(path)
	to := resp.Header.Get("Location")
	if resp.StatusCode != http.StatusSeeOther || !strings.HasPrefix(to, b.e.idp.URL+"/authorize?") {
		b.e.t.Fatalf("GET %s: %d to %q: %s", path, resp.StatusCode, to, body)
	}
	return b.e.idp.Visit(b.e.t, to).RequestURI()
}

// leaveFromProfile is leave for the actions of a signed-in user.
func (b *browser) leaveFromProfile(action string, form url.Values) string {
	b.e.t.Helper()
	resp, body := b.post("/user/profile/provider/"+action, form)
	to := resp.Header.Get("HX-Redirect")
	if !strings.HasPrefix(to, b.e.idp.URL+"/authorize?") {
		b.e.t.Fatalf("%s: %d to %q: %s", action, resp.StatusCode, to, body)
	}
	return b.e.idp.Visit(b.e.t, to).RequestURI()
}

// returnTo comes back from the provider and returns where the page moves on to.
func (b *browser) returnTo(callback string) (next string, status int, body string) {
	b.e.t.Helper()
	resp, body := b.do("GET", callback, nil, true)
	_, next, _ = strings.Cut(resp.Header.Get("Refresh"), "url=")
	return next, resp.StatusCode, body
}

func (b *browser) signedInAs() string {
	s := b.cookies["wiekko_session"]
	if s == nil {
		return ""
	}
	u, _, err := b.e.svc.Auth.ValidateSession(context.Background(), s.Value)
	if err != nil {
		return ""
	}
	return u.Username
}

// connected invites a user with a password and connects them to subject.
func (e externalEnv) connected(name, role, subject string) *browser {
	e.t.Helper()
	b := e.browser(e.invite(name, role))
	e.idp.Person = oidctest.Person{Subject: subject, Username: name}
	next, status, body := b.returnTo(b.leaveFromProfile("connect", url.Values{"password": {goodPassword}}))
	if next != "/user/profile?notice=provider-connected" {
		e.t.Fatalf("connect %s: %d to %q: %s", name, status, next, body)
	}
	return b
}

func (e externalEnv) actions(userID string) string {
	e.t.Helper()
	entries, _, err := e.svc.Audit.AdminList(context.Background(), e.admin, service.AuditFilterInput{EntityType: service.AuditEntityUser}, 100, 0)
	if err != nil {
		e.t.Fatal(err)
	}
	var out []string
	for _, a := range entries {
		if a.EntityID == userID {
			out = append(out, a.Action)
		}
	}
	return strings.Join(out, " ")
}

// TestExternalSignInOff: without a provider, nothing changes.
func TestExternalSignInOff(t *testing.T) {
	dbtest.Each(t, func(t *testing.T, driver string, db *sql.DB) {
		e := adminRoleEnv{newAccountEnv(t, driver, db), t}
		for _, path := range []string{"/login/oidc", "/login/oidc/register"} {
			if resp, _ := e.get(path); resp.StatusCode != http.StatusNotFound {
				t.Errorf("GET %s: %d", path, resp.StatusCode)
			}
		}
		if _, body := e.get("/login"); strings.Contains(body, "data-external-sign-in") {
			t.Error("the sign-in page offers a provider")
		}
		root := e.signIn("root")
		if _, body := e.send(root, "", "", "GET", "/user/profile"); strings.Contains(body, "provider-card") || !strings.Contains(body, "Change Password") {
			t.Error("the profile offers a provider, or no password change")
		}
		if resp, body := e.send(root, "", "", "GET", "/api/v1/user/me/external-sign-in"); resp.StatusCode != http.StatusOK || !strings.Contains(body, `"available":false`) {
			t.Errorf("API status: %d %s", resp.StatusCode, body)
		}
		if resp, _ := e.send(root, "", csrfToken(t, e.accountEnv, root), "POST", "/api/v1/user/me/external-sign-in/connect"); resp.StatusCode != http.StatusNotFound {
			t.Errorf("API connect: %d", resp.StatusCode)
		}
	})
}

// TestExternalSignIn: a connected user signs in by subject alone; email and
// username never open an account.
func TestExternalSignIn(t *testing.T) {
	dbtest.Each(t, func(t *testing.T, driver string, db *sql.DB) {
		e := newExternalEnv(t, driver, db, false)
		e.connected("ada", model.RoleViewer, "subject-ada")
		if got := e.actions(e.user("ada").ID); got != "connect_provider" {
			t.Errorf("audit trail = %q", got)
		}
		if _, body := e.get("/login"); !strings.Contains(body, "Sign in with Pocket ID") || !strings.Contains(body, `name="password"`) {
			t.Error("the sign-in page lacks the provider or the password")
		}

		// Another name and address there make no difference.
		e.idp.Person = oidctest.Person{Subject: "subject-ada", Username: "root", Email: "root@localhost"}
		b := e.browser()
		if next, status, body := b.returnTo(b.leave("/login/oidc")); next != "/" || b.signedInAs() != "ada" {
			t.Fatalf("signed in as %q, %d to %q: %s", b.signedInAs(), status, next, body)
		}
		if c := b.cookies["wiekko_session"]; c.SameSite != http.SameSiteStrictMode || !c.HttpOnly {
			t.Errorf("session cookie = %+v (SC-30)", c)
		}
		if b.cookies["wiekko_oidc"] != nil {
			t.Error("the cookie of the trip was not removed")
		}

		// Nor do the administrator's name and address open their account.
		e.idp.Person = oidctest.Person{Subject: "subject-eve", Username: "root", Email: "root@localhost"}
		b = e.browser()
		if next, status, body := b.returnTo(b.leave("/login/oidc")); next != "" || status != http.StatusForbidden ||
			b.signedInAs() != "" || !strings.Contains(body, "invitation") {
			t.Errorf("stranger: signed in as %q, %d to %q", b.signedInAs(), status, next)
		}

		// Accounts that are locked or await approval stay out.
		for _, blocked := range []string{model.UserStatusLocked, model.UserStatusPendingApproval} {
			if err := e.st.User.UpdateStatus(context.Background(), e.user("ada").ID, blocked); err != nil {
				t.Fatal(err)
			}
			e.idp.Person = oidctest.Person{Subject: "subject-ada"}
			b = e.browser()
			if _, status, _ := b.returnTo(b.leave("/login/oidc")); status != http.StatusForbidden || b.signedInAs() != "" {
				t.Errorf("%s account: %d, signed in as %q", blocked, status, b.signedInAs())
			}
		}
	})
}

// TestExternalSignInRefusesManipulation: answers that do not belong to this
// browser's trip, or were used, are refused.
func TestExternalSignInRefusesManipulation(t *testing.T) {
	dbtest.Each(t, func(t *testing.T, driver string, db *sql.DB) {
		e := newExternalEnv(t, driver, db, false)
		e.connected("ada", model.RoleViewer, "subject-ada")
		refused := func(what string, b *browser, callback string) {
			t.Helper()
			if next, status, _ := b.returnTo(callback); next != "" || status < 400 || b.signedInAs() != "" {
				t.Errorf("%s: %d to %q, signed in as %q", what, status, next, b.signedInAs())
			}
		}
		change := func(callback, key, value string) string {
			u, _ := url.Parse(callback)
			q := u.Query()
			q.Set(key, value)
			u.RawQuery = q.Encode()
			return u.RequestURI()
		}

		victim, attacker := e.browser(), e.browser()
		callback := victim.leave("/login/oidc")
		refused("no cookie", e.browser(), callback)
		attacker.leave("/login/oidc")
		refused("another browser's answer", attacker, callback)
		refused("other state", victim, change(callback, "state", "guess"))
		// None of that ended the real trip.
		if next, _, _ := victim.returnTo(callback); next != "/" || victim.signedInAs() != "ada" {
			t.Fatal("the real answer was refused")
		}

		b := e.browser()
		callback = b.leave("/login/oidc")
		trip := b.cookies["wiekko_oidc"]
		b.returnTo(callback)
		refused("replay", e.browser(trip), callback)

		b = e.browser()
		refused("other provider's answer", b, change(b.leave("/login/oidc"), "iss", "https://evil.example.com"))
		b = e.browser()
		refused("made-up code", b, change(b.leave("/login/oidc"), "code", "guess"))
		b = e.browser()
		refused("cancelled", b, change(b.leave("/login/oidc"), "error", "access_denied"))

		b = e.browser()
		callback = b.leave("/login/oidc")
		if _, err := db.ExecContext(context.Background(), `UPDATE external_flows SET expires_at = '2020-01-01T00:00:00Z'`); err != nil {
			t.Fatal(err)
		}
		refused("expired", b, callback)

		e.idp.ForgeSignature = true
		b = e.browser()
		refused("forged token", b, b.leave("/login/oidc"))
	})
}

// TestExternalSignInUnavailable: with the provider down, passwords work and
// the page says what is wrong.
func TestExternalSignInUnavailable(t *testing.T) {
	dbtest.Each(t, func(t *testing.T, driver string, db *sql.DB) {
		e := newExternalEnv(t, driver, db, false)
		e.idp.Broken = true
		resp, body := e.get("/login/oidc")
		if resp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(body, "Pocket ID cannot be reached") || !strings.Contains(body, `name="password"`) {
			t.Errorf("provider down: %d %s", resp.StatusCode, body)
		}
		e.signIn("root")
	})
}

// TestExternalInvitation: an invited person creates an account without a
// password, which keeps the invited address and role, and can use everything
// that asks others for their password.
func TestExternalInvitation(t *testing.T) {
	dbtest.Each(t, func(t *testing.T, driver string, db *sql.DB) {
		e := newExternalEnv(t, driver, db, false)
		ctx := context.Background()
		invite := func(email string) string {
			t.Helper()
			inv, err := e.svc.Invitation.Create(ctx, e.admin, email, e.product.ID, model.RoleTester)
			if err != nil {
				t.Fatal(err)
			}
			return "/accept-invite/" + inv.RawToken
		}
		link := invite("dana@example.com")
		if _, body := e.get(link); !strings.Contains(body, link+"/oidc") {
			t.Fatal("the invitation does not offer the provider")
		}
		dana := oidctest.Person{Subject: "subject-dana", Username: "dana@private.example", Email: "dana@private.example", Name: "Dana D."}
		e.idp.Person = dana
		b := e.browser()
		if next, status, body := b.returnTo(b.leave(link + "/oidc")); next != "/login/oidc/register" {
			t.Fatalf("back from the provider: %d to %q: %s", status, next, body)
		}
		if _, err := e.st.User.GetByUsername(ctx, "dana"); err == nil {
			t.Fatal("account created before the person chose a username")
		}
		_, body := b.get("/login/oidc/register")
		for _, want := range []string{`value="dana"`, `value="dana@example.com"`, `value="Dana D."`, "Aviary", "tester"} {
			if !strings.Contains(body, want) {
				t.Errorf("registration form lacks %q", want)
			}
		}
		if strings.Contains(body, `type="password"`) || strings.Contains(body, "private.example") {
			t.Error("registration form asks for a password or shows the provider's address")
		}
		if resp, body := b.post("/login/oidc/register", url.Values{"username": {"root"}}); resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "already taken") {
			t.Errorf("taken username: %d", resp.StatusCode)
		}
		// The address of the form is not believed.
		resp, body := b.post("/login/oidc/register", url.Values{"username": {"dana"}, "email": {"other@example.com"}})
		if resp.StatusCode != http.StatusSeeOther || b.signedInAs() != "dana" {
			t.Fatalf("register: %d %s", resp.StatusCode, body)
		}
		user := e.user("dana")
		if user.Email != "dana@example.com" || user.HasPassword() || user.IsAdmin || user.Status != model.UserStatusActive {
			t.Errorf("user = %+v", user)
		}
		if role, err := e.st.ProductRole.GetByUserAndProduct(ctx, user.ID, e.product.ID); err != nil || role.Role != model.RoleTester {
			t.Errorf("role = %+v, %v", role, err)
		}
		if got := e.actions(user.ID); !strings.Contains(got, "create") || !strings.Contains(got, "connect_provider") {
			t.Errorf("audit trail = %q", got)
		}
		if resp, _ := e.get(link); resp.StatusCode != http.StatusNotFound {
			t.Errorf("invitation still usable: %d", resp.StatusCode)
		}
		for _, password := range []string{"", "x"} {
			if _, err := e.svc.Auth.Login(ctx, "dana", password, "", ""); err == nil {
				t.Errorf("signed in with the password %q", password)
			}
		}
		// Somebody with an account does not use up another invitation.
		second := invite("more@example.com")
		other := e.browser()
		if _, status, _ := other.returnTo(other.leave(second + "/oidc")); status != http.StatusConflict {
			t.Errorf("invitation for somebody with an account: %d", status)
		}
		if resp, _ := e.get(second); resp.StatusCode != http.StatusOK {
			t.Errorf("that invitation was used up: %d", resp.StatusCode)
		}

		// What asks others for a password asks for a fresh sign-in.
		token := url.Values{"name": {"t"}, "scope_account": {"write"}, "products_mode": {"all"}}
		unconfirmed := func(when string) {
			t.Helper()
			if _, body := b.post("/user/tokens", token); strings.Contains(body, "nxm_") {
				t.Errorf("%s: token with the account scope created", when)
			}
			if resp, _ := b.post("/user/profile/delete", url.Values{"password": {""}}); resp.StatusCode != http.StatusUnprocessableEntity {
				t.Errorf("%s: deletion: %d", when, resp.StatusCode)
			}
			b.post("/user/profile/password", url.Values{"new_password": {goodPassword}, "confirm_password": {goodPassword}})
			if e.user("dana").HasPassword() {
				t.Fatalf("%s: password set", when)
			}
			if resp, _ := b.post("/user/profile/provider/disconnect", nil); resp.StatusCode != http.StatusOK || !e.isConnected(user) {
				t.Errorf("%s: disconnected the only way in", when)
			}
		}
		unconfirmed("before confirming")
		_, body = b.get("/user/profile")
		if !strings.Contains(body, "Confirm with Pocket ID") || strings.Contains(body, `name="old_password"`) {
			t.Error("the profile does not offer to confirm at the provider")
		}

		e.idp.SignedInAgo = time.Hour
		if _, status, _ := b.returnTo(b.leaveFromProfile("confirm", nil)); status != http.StatusForbidden {
			t.Errorf("old sign-in at the provider: %d", status)
		}
		e.idp.SignedInAgo = 0
		e.idp.Claims = func(c map[string]any) { delete(c, "auth_time") }
		if _, status, _ := b.returnTo(b.leaveFromProfile("confirm", nil)); status != http.StatusForbidden {
			t.Errorf("provider without auth_time: %d", status)
		}
		e.idp.Claims = nil
		e.idp.Person = oidctest.Person{Subject: "subject-eve"}
		if _, status, _ := b.returnTo(b.leaveFromProfile("confirm", nil)); status != http.StatusForbidden {
			t.Errorf("somebody else confirmed: %d", status)
		}
		unconfirmed("after failed confirmations")

		e.idp.Person = dana
		if next, _, body := b.returnTo(b.leaveFromProfile("confirm", url.Values{"return_to": {"tokens"}})); next != "/user/tokens?notice=provider-confirmed" {
			t.Fatalf("confirm: to %q: %s", next, body)
		}
		if _, body := b.post("/user/tokens", token); !strings.Contains(body, "nxm_") {
			t.Errorf("token after confirming: %s", body)
		}
		// Another session of the same user is not confirmed.
		elsewhere := e.browser()
		elsewhere.returnTo(elsewhere.leave("/login/oidc"))
		if _, body := elsewhere.post("/user/tokens", token); elsewhere.signedInAs() != "dana" || strings.Contains(body, "nxm_") {
			t.Error("the confirmation counts in another session")
		}
		// It wears off.
		if _, err := db.ExecContext(ctx, `UPDATE sessions SET confirmed_at = '2020-01-01T00:00:00Z' WHERE confirmed_at IS NOT NULL`); err != nil {
			t.Fatal(err)
		}
		unconfirmed("after a while")

		b.returnTo(b.leaveFromProfile("confirm", nil))
		if resp, body := b.post("/user/profile/password", url.Values{"new_password": {goodPassword}, "confirm_password": {goodPassword}}); resp.Header.Get("HX-Redirect") == "" {
			t.Fatalf("set a password: %s", body)
		}
		if b.signedInAs() != "dana" || elsewhere.signedInAs() != "" {
			t.Error("setting a password must end the other sessions only")
		}
		e.signIn("dana")
		if b.post("/user/profile/provider/disconnect", nil); e.isConnected(user) {
			t.Error("not disconnected")
		}
		if got := e.actions(user.ID); !strings.Contains(got, "disconnect_provider") {
			t.Errorf("audit trail = %q", got)
		}
		b = e.browser()
		if _, status, _ := b.returnTo(b.leave("/login/oidc")); status != http.StatusForbidden {
			t.Errorf("sign-in after disconnecting: %d", status)
		}
	})
}

func (e externalEnv) isConnected(u *model.User) bool {
	e.t.Helper()
	c, err := e.svc.External.Connection(context.Background(), u)
	if err != nil {
		e.t.Fatal(err)
	}
	return c != nil
}

// TestExternalSelfRegistration follows the installation's rules, including
// approval by an administrator.
func TestExternalSelfRegistration(t *testing.T) {
	dbtest.Each(t, func(t *testing.T, driver string, db *sql.DB) {
		e := newExternalEnv(t, driver, db, false)
		e.setting("self_registration_enabled", "true")
		e.setting("moderation_enabled", "true")
		e.idp.Person = oidctest.Person{Subject: "subject-nina", Username: "nina", Email: "nina@example.com"}
		b := e.browser()
		if next, _, _ := b.returnTo(b.leave("/login/oidc")); next != "/login/oidc/register" {
			t.Fatalf("to %q", next)
		}
		form := url.Values{"username": {"nina"}, "email": {"nina@example.com"}}
		// The address of an existing account connects to nothing.
		if resp, body := b.post("/login/oidc/register", url.Values{"username": {"nina"}, "email": {"root@localhost"}}); resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "email address already exists") {
			t.Errorf("address of another account: %d", resp.StatusCode)
		}
		if resp, body := b.post("/login/oidc/register", form); resp.StatusCode != http.StatusOK || !strings.Contains(body, "approve") || b.signedInAs() != "" {
			t.Fatalf("register: %d %s", resp.StatusCode, body)
		}
		nina := e.user("nina")
		if nina.Status != model.UserStatusPendingApproval || nina.IsAdmin {
			t.Errorf("user = %+v", nina)
		}
		b = e.browser()
		if _, status, _ := b.returnTo(b.leave("/login/oidc")); status != http.StatusForbidden {
			t.Errorf("sign-in before approval: %d", status)
		}
		if err := e.svc.User.AdminApproveUser(context.Background(), nina.ID); err != nil {
			t.Fatal(err)
		}
		b = e.browser()
		if b.returnTo(b.leave("/login/oidc")); b.signedInAs() != "nina" {
			t.Error("no sign-in after approval")
		}

		// Registration closed while somebody chooses a username.
		// Without a username from the provider, the address suggests one.
		e.idp.Person = oidctest.Person{Subject: "subject-late", Email: "late@example.com"}
		b = e.browser()
		b.returnTo(b.leave("/login/oidc"))
		if _, body := b.get("/login/oidc/register"); !strings.Contains(body, `value="late"`) {
			t.Error("no username suggested from the email address")
		}
		e.setting("self_registration_enabled", "false")
		if b.post("/login/oidc/register", url.Values{"username": {"late"}, "email": {"late@example.com"}}); b.signedInAs() != "" {
			t.Error("registered although registration is closed")
		}
	})
}

// TestExternalConnect: connecting takes the password, and one person at the
// provider belongs to one user.
func TestExternalConnect(t *testing.T) {
	dbtest.Each(t, func(t *testing.T, driver string, db *sql.DB) {
		e := newExternalEnv(t, driver, db, false)
		e.connected("ada", model.RoleViewer, "subject-ada")
		b := e.browser(e.invite("bob", model.RoleViewer))
		for _, password := range []string{"", "wrong"} {
			if resp, body := b.post("/user/profile/provider/connect", url.Values{"password": {password}}); resp.Header.Get("HX-Redirect") != "" || !strings.Contains(body, "provider-card") {
				t.Errorf("connect with the password %q went on", password)
			}
		}
		e.idp.Person = oidctest.Person{Subject: "subject-ada"}
		if _, status, _ := b.returnTo(b.leaveFromProfile("connect", url.Values{"password": {goodPassword}})); status != http.StatusConflict || e.isConnected(e.user("bob")) {
			t.Errorf("connected to somebody else's sign-in: %d", status)
		}
		// Signing out on the way ends the trip.
		e.idp.Person = oidctest.Person{Subject: "subject-bob"}
		callback := b.leaveFromProfile("connect", url.Values{"password": {goodPassword}})
		if err := e.svc.Auth.Logout(context.Background(), b.cookies["wiekko_session"].Value); err != nil {
			t.Fatal(err)
		}
		if _, status, _ := b.returnTo(callback); status != http.StatusBadRequest || e.isConnected(e.user("bob")) {
			t.Errorf("connected after signing out: %d", status)
		}
		// So does the end of the session.
		b = e.browser(e.signIn("bob"))
		callback = b.leaveFromProfile("connect", url.Values{"password": {goodPassword}})
		if _, err := db.ExecContext(context.Background(), `UPDATE sessions SET expires_at = '2020-01-01T00:00:00Z'`); err != nil {
			t.Fatal(err)
		}
		if _, status, _ := b.returnTo(callback); status != http.StatusBadRequest || e.isConnected(e.user("bob")) {
			t.Errorf("connected after the session expired: %d", status)
		}
	})
}

// TestExternalSecondFactor: Wiekko asks for its own second factor unless the
// server declares that the provider's sign-in is enough.
func TestExternalSecondFactor(t *testing.T) {
	const name = "ada"
	for _, enough := range []bool{false, true} {
		dbtest.Each(t, func(t *testing.T, driver string, db *sql.DB) {
			e := newExternalEnv(t, driver, db, enough)
			ctx := context.Background()
			e.connected(name, model.RoleViewer, "subject-"+name)
			user := e.user(name)

			// Without an authenticator app, a product that requires 2FA is open
			// only if the provider counts.
			e.product.TwoFactorRequired = true
			if err := e.st.Product.Update(ctx, e.product); err != nil {
				t.Fatal(err)
			}
			b := e.browser()
			b.returnTo(b.leave("/login/oidc"))
			if resp, _ := b.get("/products/" + e.product.ID + "/requirements"); (resp.StatusCode == http.StatusOK) != enough {
				t.Errorf("enough %v: product that requires 2FA: %d", enough, resp.StatusCode)
			}
			if resp, _ := b.get("/api/v1/products/" + e.product.ID); (resp.StatusCode == http.StatusOK) != enough {
				t.Errorf("enough %v: the same through the API: %d", enough, resp.StatusCode)
			}
			// A session opened with the password does not.
			if resp, _ := e.send(e.signIn(name), "", "", "GET", "/products/"+e.product.ID+"/requirements"); resp.StatusCode != http.StatusSeeOther {
				t.Errorf("enough %v: session with a password: %d", enough, resp.StatusCode)
			}

			// With one, the code is asked for unless the provider counts.
			setup, err := e.svc.TwoFactor.BeginSetup(ctx, user.ID)
			if err != nil {
				t.Fatal(err)
			}
			code := func(ahead int64) string {
				c, err := totp.CodeAt(setup.Secret, totp.Step(time.Now())+ahead)
				if err != nil {
					t.Fatal(err)
				}
				return c
			}
			if _, err := e.svc.TwoFactor.ConfirmSetup(ctx, user.ID, code(0)); err != nil {
				t.Fatal(err)
			}
			b = e.browser()
			next, _, _ := b.returnTo(b.leave("/login/oidc"))
			if enough {
				if next != "/" || b.signedInAs() != name {
					t.Errorf("provider counts, but the sign-in went to %q", next)
				}
				return
			}
			if next != "/login/totp" || b.signedInAs() != "" {
				t.Fatalf("no code asked for: to %q, signed in as %q", next, b.signedInAs())
			}
			if _, body := b.get(next); !strings.Contains(body, "authenticator app") {
				t.Error("no form for the code")
			}
			if b.post(next, url.Values{"code": {"000000"}}); b.signedInAs() != "" {
				t.Error("signed in with a wrong code")
			}
			if b.post(next, url.Values{"code": {code(1)}}); b.signedInAs() != name {
				t.Error("not signed in with the right code")
			}
		})
	}
}

// TestExternalSignInAPI covers the same actions through the REST API (AC-86).
func TestExternalSignInAPI(t *testing.T) {
	dbtest.Each(t, func(t *testing.T, driver string, db *sql.DB) {
		e := newExternalEnv(t, driver, db, false)
		const path = "/api/v1/user/me/external-sign-in"
		b := e.browser(e.invite("ada", model.RoleViewer))
		call := func(method, path string, body string) (int, string, map[string]any) {
			t.Helper()
			r, err := http.NewRequest(method, e.srv.URL+path, strings.NewReader(body))
			if err != nil {
				t.Fatal(err)
			}
			session := b.cookies["wiekko_session"]
			_, csrf, err := e.svc.Auth.ValidateSession(context.Background(), session.Value)
			if err != nil {
				t.Fatal(err)
			}
			r.AddCookie(session)
			r.Header.Set("X-CSRF-Token", csrf)
			r.Header.Set("Content-Type", "application/json")
			resp, err := e.client().Do(r)
			if err != nil {
				t.Fatal(err)
			}
			for _, c := range resp.Cookies() {
				b.cookies[c.Name] = c
			}
			text := readBody(t, resp)
			var answer struct{ Data map[string]any }
			_ = json.Unmarshal([]byte(text), &answer)
			return resp.StatusCode, text, answer.Data
		}
		if status, body, _ := call("POST", path+"/connect", `{"password":"wrong"}`); status != http.StatusBadRequest || !strings.Contains(body, "INVALID_PASSWORD") {
			t.Errorf("wrong password: %d %s", status, body)
		}
		if status, body, _ := call("POST", path+"/confirm", ``); status != http.StatusConflict || !strings.Contains(body, "NOT_CONNECTED") {
			t.Errorf("confirm without a connection: %d %s", status, body)
		}
		e.idp.Person = oidctest.Person{Subject: "subject-ada"}
		status, body, data := call("POST", path+"/connect", `{"password":"`+goodPassword+`"}`)
		if status != http.StatusOK {
			t.Fatalf("connect: %d %s", status, body)
		}
		b.returnTo(e.idp.Visit(t, data["authorization_url"].(string)).RequestURI())
		if _, body, data := call("GET", path, ""); data["connected"] != true || data["provider"] != "Pocket ID" || data["has_password"] != true {
			t.Errorf("status after connecting: %s", body)
		}

		// A user without a password: each refusal says what to do.
		if _, err := db.ExecContext(context.Background(), `UPDATE users SET password_hash = '' WHERE username = 'ada'`); err != nil {
			t.Fatal(err)
		}
		for _, c := range [][3]string{
			{"POST", "/api/v1/user/me/password", `{"new_password":"` + goodPassword + `"}`},
			{"POST", "/api/v1/user/me/delete", `{}`},
			{"POST", "/api/v1/user/me/tokens", `{"name":"t","scopes":["account:write"]}`},
		} {
			if status, body, _ := call(c[0], c[1], c[2]); status != http.StatusForbidden || !strings.Contains(body, "CONFIRMATION_REQUIRED") {
				t.Errorf("%s: %d %s", c[1], status, body)
			}
		}
		if status, body, _ := call("DELETE", path, ""); status != http.StatusConflict || !strings.Contains(body, "ONLY_WAY_TO_SIGN_IN") {
			t.Errorf("disconnect the only way in: %d %s", status, body)
		}
		_, _, data = call("POST", path+"/confirm", "")
		b.returnTo(e.idp.Visit(t, data["authorization_url"].(string)).RequestURI())
		if status, body, _ := call("POST", "/api/v1/user/me/password", `{"new_password":"`+goodPassword+`"}`); status != http.StatusOK {
			t.Errorf("set a password: %d %s", status, body)
		}
		if status, body, _ := call("DELETE", path, ""); status != http.StatusOK || e.isConnected(e.user("ada")) {
			t.Errorf("disconnect: %d %s", status, body)
		}

		// A token cannot go to the provider, nor stand in for a confirmation.
		pat, err := e.svc.PAT.Create(context.Background(), e.admin, service.CreatePATInput{Name: "t", Grants: access.Grants{access.Account: access.Write}, Password: goodPassword})
		if err != nil {
			t.Fatal(err)
		}
		if resp, body := e.send(nil, pat.RawToken, "", "POST", path+"/connect"); resp.StatusCode != http.StatusForbidden || !strings.Contains(body, "SESSION_REQUIRED") {
			t.Errorf("connect with a token: %d %s", resp.StatusCode, body)
		}
		if resp, _ := e.send(nil, pat.RawToken, "", "GET", path); resp.StatusCode != http.StatusOK {
			t.Errorf("status with a token: %d", resp.StatusCode)
		}
	})
}

// TestExternalSignInLogs: neither who signed in nor any secret reaches the log
// (SC-47), also when something goes wrong.
func TestExternalSignInLogs(t *testing.T) {
	var logged bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logged, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })
	dbtest.Each(t, func(t *testing.T, driver string, db *sql.DB) {
		logged.Reset()
		e := newExternalEnv(t, driver, db, false)
		person := oidctest.Person{Subject: "subject-zoe", Username: "zoe-at-provider", Email: "zoe@private.example", Name: "Zoe Z."}
		secrets := []string{person.Subject, person.Username, person.Email, person.Name, oidctest.ClientSecret}
		try := func() {
			b := e.browser()
			callback := b.leave("/login/oidc")
			u, _ := url.Parse(callback)
			secrets = append(secrets, u.Query().Get("code"), u.Query().Get("state"), b.cookies["wiekko_oidc"].Value)
			b.returnTo(callback)
		}
		e.idp.Person = person
		try() // unknown person
		e.idp.Claims = func(c map[string]any) { c["aud"] = person.Email }
		try()
		e.idp.Claims = nil
		e.setting("self_registration_enabled", "true")
		try()
		b := e.browser()
		if _, status, _ := b.returnTo(b.leave("/login/oidc") + "&error=" + url.QueryEscape(person.Email)); status < 400 {
			t.Errorf("error from the provider: %d", status)
		}
		e.idp.Broken = true
		e.get("/login/oidc/callback?code=x&state=y")
		for _, s := range secrets {
			if s == "" || strings.Contains(logged.String(), s) {
				t.Errorf("the log contains %q", s)
			}
		}
		if !strings.Contains(logged.String(), "external sign-in refused") {
			t.Error("refusals are not logged at all")
		}
	})
}
