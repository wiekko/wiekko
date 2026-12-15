// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package router

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"wiekko.net/internal/access"
	"wiekko.net/internal/database/dbtest"
	"wiekko.net/internal/model"
	"wiekko.net/internal/service"
	"wiekko.net/internal/store"
)

// notifyEnv is an accountEnv with a few people and shorthands for what they do.
type notifyEnv struct {
	*accountEnv
	ctx     context.Context
	cookies map[string]*http.Cookie
	users   map[string]*model.User
}

// newNotifyEnv invites ada (owner), bo (developer) and cy (viewer).
func newNotifyEnv(t *testing.T, driver string, db *sql.DB) *notifyEnv {
	t.Helper()
	e := &notifyEnv{newAccountEnv(t, driver, db), context.Background(), map[string]*http.Cookie{}, map[string]*model.User{}}
	for name, role := range map[string]string{"ada": model.RoleOwner, "bo": model.RoleDeveloper, "cy": model.RoleViewer} {
		e.cookies[name] = e.invite(name, role)
		u, _, err := e.svc.Auth.ValidateSession(e.ctx, e.cookies[name].Value)
		if err != nil {
			t.Fatal(err)
		}
		e.users[name] = u
	}
	return e
}

func (e *notifyEnv) ok(err error) {
	e.t.Helper()
	if err != nil {
		e.t.Fatal(err)
	}
}

func (e *notifyEnv) task(by, title string) string {
	e.t.Helper()
	r, err := e.svc.Backlog.CreateRequirement(e.ctx, e.users[by], service.CreateRequirementInput{
		ProductID: e.product.ID, Kind: model.RequirementKindTask, Title: title,
	})
	e.ok(err)
	return r.ID
}

func (e *notifyEnv) comment(by, ownerType, id string) {
	e.t.Helper()
	_, err := e.svc.Discussion.CreateComment(e.ctx, e.users[by], e.product.ID, ownerType, id, "Hm.")
	e.ok(err)
}

// status returns the ID of a product status.
func (e *notifyEnv) status(name string) string {
	e.t.Helper()
	list, err := e.st.Status.ListByProductID(e.ctx, e.product.ID, model.RequirementKindRequirement)
	e.ok(err)
	for _, s := range list {
		if s.Name == name {
			return s.ID
		}
	}
	e.t.Fatalf("no status %q", name)
	return ""
}

func (e *notifyEnv) list(who string) []*service.NotificationView {
	e.t.Helper()
	list, total, err := e.svc.Notification.List(e.ctx, e.users[who], false, store.ListParams{})
	e.ok(err)
	if total != len(list) {
		e.t.Errorf("%s: total %d, listed %d", who, total, len(list))
	}
	return list
}

// expect checks who has been notified of what since the last call.
func (e *notifyEnv) expect(want map[string]string) {
	e.t.Helper()
	for name, u := range e.users {
		var kinds []string
		for _, n := range e.list(name) {
			if n.ReadAt == "" {
				kinds = append(kinds, n.Kind)
			}
		}
		if got := strings.Join(kinds, ","); got != want[name] {
			e.t.Errorf("%s was notified of %q, want %q", name, got, want[name])
		}
		_, err := e.svc.Notification.MarkAllRead(e.ctx, u)
		e.ok(err)
	}
}

// do sends a request with a session, or a bearer token when token is set.
func (e *notifyEnv) do(who, token, method, path string) (*http.Response, string) {
	e.t.Helper()
	req, err := http.NewRequest(method, e.srv.URL+path, nil)
	e.ok(err)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	} else {
		req.AddCookie(e.cookies[who])
		_, csrf, err := e.svc.Auth.ValidateSession(e.ctx, e.cookies[who].Value)
		e.ok(err)
		req.Header.Set("X-CSRF-Token", csrf)
	}
	resp, err := e.client().Do(req)
	e.ok(err)
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	e.ok(err)
	return resp, string(body)
}

// Assignments, status changes and comments reach those an item concerns,
// once, and never whoever caused them (FR-125).
func TestNotificationRecipients(t *testing.T) {
	dbtest.Each(t, func(t *testing.T, driver string, db *sql.DB) {
		e := newNotifyEnv(t, driver, db)
		pid := e.product.ID
		backlog := e.svc.Backlog

		id := e.task("ada", "Feed the owls")
		e.expect(nil)

		e.ok(backlog.AssignRequirement(e.ctx, e.users["ada"], pid, id, e.users["bo"].ID))
		e.expect(map[string]string{"bo": "assigned"})
		e.ok(backlog.AssignRequirement(e.ctx, e.users["ada"], pid, id, e.users["bo"].ID)) // unchanged
		e.ok(backlog.AssignRequirement(e.ctx, e.users["ada"], pid, id, e.users["ada"].ID))
		e.expect(nil)

		// Ada is creator and assignee, Bo assignee: one notification each.
		e.comment("bo", "task", id)
		e.expect(map[string]string{"ada": "comment"})
		e.comment("ada", "task", id)
		e.expect(map[string]string{"bo": "comment"})

		to := e.status("Done")
		_, err := backlog.UpdateRequirement(e.ctx, e.users["ada"], pid, id, service.UpdateRequirementInput{StatusID: &to})
		e.ok(err)
		if l := e.list("bo"); l[0].Kind != "status" || l[0].Detail != "Done" || l[0].ActorName == "" ||
			len(l[0].Items) != 1 || l[0].Items[0].Title != "Feed the owls" || l[0].Items[0].Identifier == "" {
			t.Errorf("status notification: %+v", l[0])
		}
		e.expect(map[string]string{"bo": "status"})
		title := "Feed all owls"
		_, err = backlog.UpdateRequirement(e.ctx, e.users["ada"], pid, id, service.UpdateRequirementInput{StatusID: &to, Title: &title})
		e.ok(err)
		e.expect(nil)

		// A defect, whose commenter counts as well.
		d, err := backlog.CreateDefect(e.ctx, e.users["bo"], service.CreateDefectInput{ProductID: pid, Title: "Owl missing"})
		e.ok(err)
		e.comment("ada", "defect", d.ID)
		e.expect(map[string]string{"bo": "comment"})
		e.comment("bo", "defect", d.ID)
		e.expect(map[string]string{"ada": "comment"})

		// Other items have a creator too.
		m, err := e.svc.Component.CreateComponent(e.ctx, e.users["ada"], service.CreateComponentInput{ProductID: pid, Name: "Roost"})
		e.ok(err)
		e.comment("bo", "component", m.ID)
		if l := e.list("ada"); l[0].Items[0].Title != "Roost" {
			t.Errorf("component notification: %+v", l[0].Items)
		}

		// A change that fails notifies nobody.
		before := len(e.list("bo"))
		missing := "00000000-0000-4000-8000-000000000000"
		if _, err := backlog.UpdateRequirement(e.ctx, e.users["ada"], pid, id, service.UpdateRequirementInput{StatusID: &missing}); err == nil {
			t.Error("unknown status accepted")
		}
		if n := len(e.list("bo")); n != before {
			t.Errorf("a failed change left %d notifications", n-before)
		}
	})
}

// A bulk operation is one notification per recipient; a preview is none.
func TestBulkNotification(t *testing.T) {
	dbtest.Each(t, func(t *testing.T, driver string, db *sql.DB) {
		e := newNotifyEnv(t, driver, db)
		ids := []string{e.task("ada", "One"), e.task("ada", "Two"), e.task("ada", "Three"), e.task("ada", "Four"), e.task("ada", "Five")}
		req := service.BulkRequest{
			ProductID: e.product.ID, Kind: "task", Action: service.BulkAssign, Value: e.users["bo"].ID,
			IDs: append([]string{"00000000-0000-4000-8000-000000000000"}, ids...),
		}
		_, err := e.svc.Bulk.Preview(e.ctx, e.users["ada"], req)
		e.ok(err)
		e.expect(nil)

		_, err = e.svc.Bulk.Apply(e.ctx, e.users["ada"], req)
		e.ok(err)
		l := e.list("bo")
		if len(l) != 1 || l[0].ItemCount != 5 || len(l[0].Items) != store.NotificationItemsShown || l[0].Items[0].Title != "One" {
			t.Fatalf("after a bulk assignment: %d notifications, first %+v", len(l), l[0])
		}
		full, err := e.svc.Notification.Get(e.ctx, e.users["bo"], l[0].ID)
		e.ok(err)
		if len(full.Items) != 5 {
			t.Errorf("Get names %d items", len(full.Items))
		}

		// Opening it lists the items; the one of a single item leads there.
		resp, body := e.do("bo", "", http.MethodGet, "/notifications/"+l[0].ID)
		if resp.StatusCode != http.StatusOK || !strings.Contains(body, "/products/"+e.product.ID+"/tasks/"+ids[4]) {
			t.Errorf("bulk notification: %d", resp.StatusCode)
		}

		// Deleting an item takes it out, deleting all removes the notification.
		e.ok(e.svc.Backlog.DeleteRequirement(e.ctx, e.users["ada"], e.product.ID, ids[0]))
		if l = e.list("bo"); len(l) != 1 || l[0].ItemCount != 4 {
			t.Fatalf("after deleting one item: %+v", l)
		}
		for _, id := range ids[1:] {
			e.ok(e.svc.Backlog.DeleteRequirement(e.ctx, e.users["ada"], e.product.ID, id))
		}
		if l = e.list("bo"); len(l) != 0 {
			t.Errorf("after deleting all items: %d left", len(l))
		}
	})
}

// Notifications go with the access to their product, the account and the
// product, and after a while (FR-125, SC-49).
func TestNotificationLifetime(t *testing.T) {
	dbtest.Each(t, func(t *testing.T, driver string, db *sql.DB) {
		e := newNotifyEnv(t, driver, db)
		pid := e.product.ID
		rows := func() (n int) {
			t.Helper()
			e.ok(db.QueryRow(`SELECT COUNT(*) FROM notifications`).Scan(&n))
			return n
		}
		assign := func(who string) string {
			id := e.task("ada", "For "+who)
			e.ok(e.svc.Backlog.AssignRequirement(e.ctx, e.users["ada"], pid, id, e.users[who].ID))
			return id
		}

		// Nobody can read or change another user's notifications.
		assign("bo")
		foreign := e.list("bo")[0].ID
		if resp, _ := e.do("ada", "", http.MethodPost, "/api/v1/user/me/notifications/"+foreign+"/read"); resp.StatusCode != http.StatusNotFound {
			t.Errorf("foreign notification: %d", resp.StatusCode)
		}
		if l := e.list("bo"); l[0].ReadAt != "" {
			t.Error("marked as read by someone else")
		}

		// Required 2FA hides them like the product itself (SC-34).
		p, err := e.st.Product.GetByID(e.ctx, pid)
		e.ok(err)
		p.TwoFactorRequired = true
		e.ok(e.st.Product.Update(e.ctx, p))
		if l := e.list("bo"); len(l) != 0 {
			t.Error("listed without the 2FA the product requires")
		}
		p.TwoFactorRequired = false
		e.ok(e.st.Product.Update(e.ctx, p))

		// Leaving the product: none listed, none new, and the open page hears of it.
		s := openEvents(t, e.srv.URL, "", e.cookies["bo"])
		e.ok(e.svc.Product.RemoveMember(e.ctx, e.users["ada"], pid, e.users["bo"].ID))
		s.expect(`{"types":["notification"],"resync":false}`)
		if l := e.list("bo"); len(l) != 0 {
			t.Errorf("a former member still sees %d", len(l))
		}
		if resp, _ := e.do("bo", "", http.MethodGet, "/notifications/"+foreign); !strings.HasPrefix(resp.Header.Get("Location"), "/notifications?notice=") {
			t.Errorf("former member's notification leads to %q", resp.Header.Get("Location"))
		}

		// Retention.
		id := assign("cy")
		e.ok(e.svc.Notification.DeleteExpired(e.ctx))
		if len(e.list("cy")) != 1 {
			t.Error("a new notification has expired")
		}
		old := time.Now().Add(-service.NotificationRetention - time.Hour).UTC().Format("2006-01-02T15:04:05.000000Z07:00")
		if _, err := db.Exec(`UPDATE notifications SET created_at = '` + old + `'`); err != nil {
			t.Fatal(err)
		}
		e.ok(e.svc.Notification.DeleteExpired(e.ctx))
		if n := rows(); n != 0 {
			t.Errorf("%d expired notifications left", n)
		}

		// Deleting the recipient, and the actor.
		e.comment("ada", "task", id)
		e.ok(e.svc.User.AdminDeleteUser(e.ctx, e.users["cy"].ID))
		if n := rows(); n != 0 {
			t.Errorf("%d notifications of a deleted user", n)
		}
		delete(e.users, "cy")
		e.ok(e.svc.Product.AddMember(e.ctx, e.users["ada"], pid, e.users["bo"].ID, model.RoleDeveloper))
		e.comment("bo", "task", id)
		e.ok(e.svc.User.AdminDeleteUser(e.ctx, e.users["bo"].ID))
		if l := e.list("ada"); len(l) != 1 || l[0].ActorID != "" || l[0].ActorName != "" {
			t.Errorf("after deleting the actor: %+v", l)
		}

		e.ok(e.svc.Product.Delete(e.ctx, e.users["ada"], pid))
		if n := rows(); n != 0 {
			t.Errorf("%d notifications of a deleted product", n)
		}
	})
}

// The bell, its panel, the toasts and the stream that announces them.
func TestNotificationPages(t *testing.T) {
	dbtest.Each(t, func(t *testing.T, driver string, db *sql.DB) {
		e := newNotifyEnv(t, driver, db)
		pid := e.product.ID
		get := func(path string) string {
			t.Helper()
			resp, body := e.do("bo", "", http.MethodGet, path)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("GET %s: %d %s", path, resp.StatusCode, body)
			}
			return body
		}
		if body := get("/notifications/unread"); !strings.Contains(body, `data-unread="0" data-latest=""`) {
			t.Errorf("no notifications: %s", body)
		}
		if !strings.Contains(get("/"), `id="notification-bell"`) {
			t.Error("the dashboard has no bell")
		}

		// The stream needs no product, and a commit announces the change.
		s := openEvents(t, e.srv.URL, "", e.cookies["bo"])
		id := e.task("ada", `<b>Owls</b>`)
		e.ok(e.svc.Backlog.AssignRequirement(e.ctx, e.users["ada"], pid, id, e.users["bo"].ID))
		s.expect(`{"types":["notification"],"resync":false}`)

		first := e.list("bo")[0].ID
		if body := get("/notifications/unread"); strings.Contains(body, "data-notification-toast") || !strings.Contains(body, `data-unread="1" data-latest="`+first+`"`) {
			t.Errorf("a page that knows no notification yet: %s", body)
		}
		if body := get("/notifications/unread?after="); strings.Count(body, "data-notification-toast") != 1 ||
			!strings.Contains(body, "&lt;b&gt;Owls") || strings.Contains(body, "<b>Owls") {
			t.Errorf("toast for the first one: %s", body)
		}
		for range 5 {
			e.comment("ada", "task", id)
		}
		if body := get("/notifications/unread?after=" + first); strings.Count(body, "data-notification-toast") != 4 || !strings.Contains(body, "and 2 more") {
			t.Errorf("toasts for five: %s", body)
		}
		if body := get("/notifications/unread?after=" + e.list("bo")[0].ID); strings.Contains(body, "data-notification-toast") {
			t.Errorf("toasts without anything new: %s", body)
		}

		if body := get("/notifications/panel"); strings.Count(body, "<li") != 6 || !strings.Contains(body, "Mark all as read") {
			t.Errorf("panel: %s", body)
		}
		resp, _ := e.do("bo", "", http.MethodGet, "/notifications/"+first)
		if want := "/products/" + pid + "/tasks/" + id; resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != want {
			t.Errorf("opening: %d to %q", resp.StatusCode, resp.Header.Get("Location"))
		}
		if !strings.Contains(get("/notifications/unread"), `data-unread="5"`) {
			t.Error("opening did not mark it as read")
		}
		if resp, body := e.do("bo", "", http.MethodPost, "/notifications/"+e.list("bo")[0].ID+"/read?page=1"); resp.StatusCode != http.StatusOK || !strings.Contains(body, `id="notification-list"`) {
			t.Errorf("mark one on the page: %d", resp.StatusCode)
		}
		if _, body := e.do("bo", "", http.MethodPost, "/notifications/read"); strings.Contains(body, "Mark as read") {
			t.Error("unread ones left after marking all")
		}
		if !strings.Contains(get("/notifications"), "Notifications</h1>") {
			t.Error("no notifications page")
		}
	})
}

// The REST API lists and marks notifications (AC-86), within the limits of
// the token.
func TestNotificationAPI(t *testing.T) {
	dbtest.Each(t, func(t *testing.T, driver string, db *sql.DB) {
		e := newNotifyEnv(t, driver, db)
		id := e.task("ada", "Owls")
		e.ok(e.svc.Backlog.AssignRequirement(e.ctx, e.users["ada"], e.product.ID, id, e.users["bo"].ID))
		d, err := e.svc.Backlog.CreateDefect(e.ctx, e.users["bo"], service.CreateDefectInput{ProductID: e.product.ID, Title: "Loud"})
		e.ok(err)
		e.comment("ada", "defect", d.ID)

		token := func(in service.CreatePATInput) string {
			t.Helper()
			in.Name, in.Password = "t", goodPassword
			res, err := e.svc.PAT.Create(e.ctx, e.users["bo"], in)
			e.ok(err)
			return res.RawToken
		}
		const base = "/api/v1/user/me/notifications"
		type page struct {
			Data struct {
				Notifications []struct {
					ID, Kind string
					ReadAt   *string `json:"read_at"`
					Actor    struct {
						DisplayName string `json:"display_name"`
					}
					Items []struct{ ID, Identifier, Title string }
				}
				Total, Unread int
			}
		}
		list := func(token, query string) page {
			t.Helper()
			resp, body := e.do("bo", token, http.MethodGet, base+query)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("list: %d %s", resp.StatusCode, body)
			}
			var p page
			e.ok(json.Unmarshal([]byte(body), &p))
			return p
		}

		full := access.FullAccess()
		full[access.Account] = access.Write
		all := token(service.CreatePATInput{Grants: full})
		p := list(all, "?limit=1")
		if p.Data.Total != 2 || p.Data.Unread != 2 || len(p.Data.Notifications) != 1 || p.Data.Notifications[0].Kind != "comment" ||
			p.Data.Notifications[0].Items[0].ID != d.ID || p.Data.Notifications[0].Actor.DisplayName == "" {
			t.Errorf("first page: %+v", p)
		}

		// Only kinds of items and products the token reaches; no account scope, no list.
		if p := list(token(service.CreatePATInput{Grants: access.Grants{access.Account: access.Read, access.Backlog: access.Read}}), ""); p.Data.Total != 1 || p.Data.Notifications[0].Kind != "assigned" {
			t.Errorf("backlog token: %+v", p)
		}
		other, err := e.svc.Product.Create(e.ctx, e.admin, service.CreateProductInput{Name: "Other"})
		e.ok(err)
		e.ok(e.svc.Product.AddMember(e.ctx, e.admin, other.ID, e.users["bo"].ID, model.RoleViewer))
		if p := list(token(service.CreatePATInput{Grants: full, ProductsRestricted: true, ProductIDs: []string{other.ID}}), ""); p.Data.Total != 0 || p.Data.Unread != 0 {
			t.Errorf("token for another product: %+v", p)
		}
		if resp, _ := e.do("bo", token(service.CreatePATInput{Grants: access.FullAccess()}), http.MethodGet, base); resp.StatusCode != http.StatusForbidden {
			t.Errorf("token without the account scope: %d", resp.StatusCode)
		}

		one := p.Data.Notifications[0].ID
		if resp, body := e.do("bo", all, http.MethodPost, base+"/"+one+"/read"); resp.StatusCode != http.StatusOK || strings.Contains(body, `"read_at":null`) {
			t.Errorf("mark one: %d %s", resp.StatusCode, body)
		}
		if p := list(all, "?unread=true"); p.Data.Total != 1 || p.Data.Notifications[0].ID == one {
			t.Errorf("unread after marking one: %+v", p)
		}
		if _, body := e.do("bo", all, http.MethodPost, base+"/read"); !strings.Contains(body, `"marked":1`) {
			t.Errorf("mark all: %s", body)
		}
		if resp, _ := e.do("bo", all, http.MethodGet, base+"/nonsense"); resp.StatusCode != http.StatusNotFound {
			t.Errorf("unknown ID: %d", resp.StatusCode)
		}
	})
}

// Users switch kinds of notifications off and on, for themselves only
// (FR-126).
func TestNotificationSettings(t *testing.T) {
	dbtest.Each(t, func(t *testing.T, driver string, db *sql.DB) {
		e := newNotifyEnv(t, driver, db)
		const api = "/api/v1/user/me/notification-settings"
		pid := e.product.ID
		call := func(who, method, path, contentType, body string) (int, string) {
			t.Helper()
			req, err := http.NewRequest(method, e.srv.URL+path, strings.NewReader(body))
			e.ok(err)
			req.AddCookie(e.cookies[who])
			_, csrf, err := e.svc.Auth.ValidateSession(e.ctx, e.cookies[who].Value)
			e.ok(err)
			req.Header.Set("X-CSRF-Token", csrf)
			req.Header.Set("Content-Type", contentType)
			resp, err := e.client().Do(req)
			e.ok(err)
			return resp.StatusCode, readBody(t, resp)
		}
		patch := func(body string) (int, string) {
			t.Helper()
			return call("bo", http.MethodPatch, api, "application/json", body)
		}
		// everything makes one notification of each kind for Bo.
		done, open := e.status("Done"), e.status("New")
		everything := func() {
			t.Helper()
			id := e.task("ada", "Owls")
			_, err := e.svc.Backlog.UpdateRequirement(e.ctx, e.users["ada"], pid, id, service.UpdateRequirementInput{StatusID: &open})
			e.ok(err)
			e.ok(e.svc.Backlog.AssignRequirement(e.ctx, e.users["ada"], pid, id, e.users["bo"].ID))
			e.comment("ada", "task", id)
			_, err = e.svc.Backlog.UpdateRequirement(e.ctx, e.users["ada"], pid, id, service.UpdateRequirementInput{StatusID: &done})
			e.ok(err)
		}

		if _, body := e.do("bo", "", http.MethodGet, api); !strings.Contains(body, `{"assigned":true,"comment":true,"status":true}`) {
			t.Errorf("defaults: %s", body)
		}
		everything()
		e.expect(map[string]string{"bo": "status,comment,assigned"})

		if code, body := patch(`{"comment":false}`); code != http.StatusOK || !strings.Contains(body, `{"assigned":true,"comment":false,"status":true}`) {
			t.Errorf("comments off: %d %s", code, body)
		}
		if n := len(e.list("bo")); n != 3 {
			t.Errorf("switching a kind off left %d of 3 notifications", n)
		}
		everything()
		e.expect(map[string]string{"bo": "status,assigned"})

		// The profile page switches one kind at a time.
		code, body := call("bo", http.MethodPatch, "/user/profile/notifications", "application/x-www-form-urlencoded", "kind=assigned&value=false")
		if code != http.StatusOK || !strings.Contains(body, `aria-checked="false"`) || !strings.Contains(body, `&#34;value&#34;:&#34;true&#34;`) {
			t.Errorf("switch: %d %s", code, body)
		}
		if _, body := e.do("bo", "", http.MethodGet, "/user/profile"); strings.Count(body, `id="notify-`) != 12 ||
			strings.Count(body, `aria-checked="false"`) != 2 {
			t.Error("the profile does not show the settings")
		}
		everything()
		e.expect(map[string]string{"bo": "status"})

		// Bulk operations respect it, and others are not affected.
		_, err := e.svc.Bulk.Apply(e.ctx, e.users["ada"], service.BulkRequest{
			ProductID: pid, Kind: "task", Action: service.BulkAssign, Value: e.users["bo"].ID, IDs: []string{e.task("ada", "A"), e.task("ada", "B")},
		})
		e.ok(err)
		e.expect(nil)
		id := e.task("ada", "Cy's")
		e.ok(e.svc.Backlog.AssignRequirement(e.ctx, e.users["ada"], pid, id, e.users["cy"].ID))
		e.expect(map[string]string{"cy": "assigned"})

		if code, _ := patch(`{"assigned":true,"comment":true}`); code != http.StatusOK {
			t.Errorf("on again: %d", code)
		}
		everything()
		e.expect(map[string]string{"bo": "status,comment,assigned"})

		// A request with a mistake changes nothing.
		for _, bad := range []string{`{"status":false,"nonsense":true}`, `{"status":null}`, `{"status":"off"}`} {
			if code, body := patch(bad); code != http.StatusBadRequest {
				t.Errorf("%s: %d %s", bad, code, body)
			}
		}
		if s, err := e.svc.Notification.Settings(e.ctx, e.users["bo"]); err != nil || !s["status"] {
			t.Errorf("after bad requests: %v, %v", s, err)
		}
	})
}
