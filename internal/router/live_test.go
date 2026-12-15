// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package router

import (
	"bufio"
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"wiekko.net/internal/database/dbtest"
	"wiekko.net/internal/model"
	"wiekko.net/internal/service"
)

// eventStream reads the live event stream of a product.
type eventStream struct {
	t     *testing.T
	lines chan string // closed when the stream ends
}

func openEvents(t *testing.T, base, productID string, cookie *http.Cookie) *eventStream {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/products/"+productID+"/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.AddCookie(cookie)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if ct := resp.Header.Get("Content-Type"); resp.StatusCode != http.StatusOK || ct != "text/event-stream" {
		t.Fatalf("events: %d %q", resp.StatusCode, ct)
	}
	s := &eventStream{t: t, lines: make(chan string, 100)}
	go func() {
		defer close(s.lines)
		defer func() { _ = resp.Body.Close() }()
		for sc := bufio.NewScanner(resp.Body); sc.Scan(); {
			s.lines <- sc.Text()
		}
	}()
	s.expect("retry: ")
	return s
}

// expect skips to the first line containing want.
func (s *eventStream) expect(want string) {
	s.t.Helper()
	timeout := time.After(10 * time.Second)
	for {
		select {
		case line, ok := <-s.lines:
			if !ok {
				s.t.Fatalf("stream ended before %q", want)
			}
			if strings.Contains(line, want) {
				return
			}
		case <-timeout:
			s.t.Fatalf("no line with %q", want)
		}
	}
}

func (s *eventStream) expectEnd() {
	s.t.Helper()
	timeout := time.After(10 * time.Second)
	for {
		select {
		case _, ok := <-s.lines:
			if !ok {
				return
			}
		case <-timeout:
			s.t.Fatal("the stream did not end")
		}
	}
}

// The live event stream tells members what changed, through the whole
// middleware stack, and ends with their access (FR-178).
func TestLiveEvents(t *testing.T) {
	dbtest.Each(t, func(t *testing.T, driver string, db *sql.DB) {
		e := newAccountEnv(t, driver, db)
		ctx := context.Background()
		pid := e.product.ID
		vera := e.invite("vera", model.RoleViewer)
		add := func(title string) {
			t.Helper()
			if _, err := e.svc.Backlog.CreateRequirement(ctx, e.admin, service.CreateRequirementInput{
				ProductID: pid, Kind: model.RequirementKindTask, Title: title,
			}); err != nil {
				t.Fatal(err)
			}
		}

		// Not signed in, or not a member.
		if resp, _ := e.get("/products/" + pid + "/events"); resp.StatusCode != http.StatusSeeOther {
			t.Errorf("anonymous: status %d", resp.StatusCode)
		}
		private, err := e.svc.Product.Create(ctx, e.admin, service.CreateProductInput{Name: "Private"})
		if err != nil {
			t.Fatal(err)
		}
		req, err := http.NewRequest(http.MethodGet, e.srv.URL+"/products/"+private.ID+"/events", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.AddCookie(vera)
		resp, err := e.client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		if body := readBody(t, resp); resp.StatusCode != http.StatusNotFound {
			t.Errorf("outsider: %d %s", resp.StatusCode, body)
		}

		// The stream outlives the server's timeouts for ordinary requests.
		srv := httptest.NewUnstartedServer(e.srv.Config.Handler)
		srv.Config.ReadTimeout = 300 * time.Millisecond
		srv.Config.WriteTimeout = 300 * time.Millisecond
		srv.Start()
		t.Cleanup(srv.Close)
		s := openEvents(t, srv.URL, pid, vera)
		time.Sleep(700 * time.Millisecond)
		add("Secret title")
		s.expect("event: change")
		s.expect(`data: {"types":["task"],"resync":false}`)

		// Signing out ends it.
		if err := e.svc.Auth.Logout(ctx, vera.Value); err != nil {
			t.Fatal(err)
		}
		add("After the logout")
		s.expect("event: end")
		s.expectEnd()

		// So does leaving the product.
		tess := e.invite("tess", model.RoleTester)
		s = openEvents(t, e.srv.URL, pid, tess)
		user, _, err := e.svc.Auth.ValidateSession(ctx, tess.Value)
		if err != nil {
			t.Fatal(err)
		}
		if err := e.svc.Product.RemoveMember(ctx, e.admin, pid, user.ID); err != nil {
			t.Fatal(err)
		}
		s.expect("event: end")
		s.expectEnd()

		// And a shutdown, without telling the browser to stay away.
		dora := e.invite("dora", model.RoleDeveloper)
		s = openEvents(t, e.srv.URL, pid, dora)
		e.svc.Changes.Close()
		s.expectEnd()
	})
}

// Every board names the product it follows and where to load it again, and
// that address renders the same board (FR-178).
func TestBoardsAreLive(t *testing.T) {
	dbtest.Each(t, func(t *testing.T, driver string, db *sql.DB) {
		e := newAccountEnv(t, driver, db)
		ctx := context.Background()
		dora := e.invite("dora", model.RoleDeveloper)
		scrum, err := e.svc.Product.Create(ctx, e.admin, service.CreateProductInput{Name: "Scrum", WorkflowMode: model.WorkflowModeScrum})
		if err != nil {
			t.Fatal(err)
		}
		user, _, err := e.svc.Auth.ValidateSession(ctx, dora.Value)
		if err != nil {
			t.Fatal(err)
		}
		if err := e.svc.Product.AddMember(ctx, e.admin, scrum.ID, user.ID, model.RoleDeveloper); err != nil {
			t.Fatal(err)
		}
		sprint, err := e.svc.Milestone.CreateSprint(ctx, e.admin, service.CreateSprintInput{
			ProductID: scrum.ID, Name: "One", StartDate: "2026-12-01", EndDate: "2026-12-14",
		})
		if err != nil {
			t.Fatal(err)
		}
		get := func(path string) string {
			t.Helper()
			req, err := http.NewRequest(http.MethodGet, e.srv.URL+path, nil)
			if err != nil {
				t.Fatal(err)
			}
			req.AddCookie(dora)
			resp, err := e.client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			body := readBody(t, resp)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("GET %s: %d", path, resp.StatusCode)
			}
			return body
		}

		kanban, sprints := "/products/"+e.product.ID, "/products/"+scrum.ID+"/sprints/"+sprint.ID
		for page, live := range map[string]string{
			kanban + "/board":          kanban + "/board",
			kanban + "/defects/board":  kanban + "/defects/board",
			sprints:                    sprints + "/tabs/board",
			sprints + "/tabs/planning": sprints + "/tabs/planning",
		} {
			productID := strings.Split(live, "/")[2]
			want := `data-live-product="` + productID + `" data-live-url="` + live + `"`
			for _, path := range []string{page, live} {
				if body := get(path); !strings.Contains(body, want) || !strings.Contains(body, "data-board ") {
					t.Errorf("%s does not carry %s with a board", path, want)
				}
			}
		}
	})
}
