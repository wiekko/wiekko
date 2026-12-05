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

// TestCampaignFailWithExistingDefect fails campaign results with a defect that
// already exists (FR-121, DF-9): the Failed step offers open defects, those
// already linked to the test case first, and linking one fails the result and
// links the defect to the test case, from the page and over the REST API.
func TestCampaignFailWithExistingDefect(t *testing.T) {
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

		login, err := e.svc.Testing.CreateTestCase(ctx, e.admin, service.CreateTestCaseInput{ProductID: pid, Title: "Login works", ExecutionMode: "manual"})
		must(err)
		logout, err := e.svc.Testing.CreateTestCase(ctx, e.admin, service.CreateTestCaseInput{ProductID: pid, Title: "Logout works", ExecutionMode: "manual"})
		must(err)
		statuses, err := e.svc.Milestone.ListStatuses(ctx, e.admin, pid, "defect")
		must(err)
		closedStatus := ""
		for _, s := range statuses {
			if s.IsClosed {
				closedStatus = s.ID
			}
		}
		if closedStatus == "" {
			t.Fatal("no closed defect status")
		}
		newDefect := func(title, statusID string) *model.Defect {
			t.Helper()
			d, err := e.svc.Backlog.CreateDefect(ctx, e.admin, service.CreateDefectInput{ProductID: pid, Title: title, StatusID: statusID})
			must(err)
			return d
		}
		session := newDefect("Session cookie lost", "")
		known := newDefect("Known login glitch", "")
		fixed := newDefect("Fixed long ago", closedStatus)
		must(e.svc.Backlog.AddDefectLink(ctx, e.admin, pid, known.ID, model.DefectLinkTargetTestCase, login.ID))

		camp, err := e.svc.Testing.CreateCampaign(ctx, e.admin, service.CreateCampaignInput{
			ProductID: pid, Name: "Release check", TestCaseIDs: []string{login.ID, logout.ID},
		})
		must(err)
		_, err = e.svc.Testing.ActivateCampaign(ctx, e.admin, pid, camp.ID)
		must(err)
		results, err := e.svc.Testing.ListCampaignResults(ctx, e.admin, pid, camp.ID)
		must(err)
		resultFor := map[string]*model.CampaignResult{}
		for _, r := range results {
			resultFor[r.TestCaseID] = r
		}

		resp, _ := e.post("/login", url.Values{"username": {"root"}, "password": {goodPassword}})
		var cookie *http.Cookie
		for _, c := range resp.Cookies() {
			if c.Name == "wiekko_session" && c.Value != "" {
				cookie = c
			}
		}
		if cookie == nil {
			t.Fatal("no session cookie")
		}
		send := func(method, path string, form url.Values) (int, string) {
			t.Helper()
			r, err := http.NewRequest(method, e.srv.URL+path, strings.NewReader(form.Encode()))
			must(err)
			r.AddCookie(cookie)
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			r.Header.Set("X-CSRF-Token", csrfToken(t, e, cookie))
			r.Header.Set("HX-Request", "true")
			resp, err := e.client().Do(r)
			must(err)
			return resp.StatusCode, readBody(t, resp)
		}

		resultURL := "/products/" + pid + "/campaigns/" + camp.ID + "/results/" + resultFor[login.ID].ID
		if _, body := send(http.MethodGet, resultURL+"/status-menu", nil); !strings.Contains(body, resultURL+"/fail-modal") {
			t.Error("Failed does not lead to the fail step")
		}
		if status, body := send(http.MethodGet, resultURL+"/fail-modal", nil); status != http.StatusOK ||
			!strings.Contains(body, resultURL+"/fail-search") || !strings.Contains(body, resultURL+"/defect-modal") {
			t.Errorf("fail step offers neither search nor create: %d %s", status, body)
		}

		_, body := send(http.MethodGet, resultURL+"/fail-search", nil)
		if strings.Contains(body, fixed.Title) {
			t.Error("closed defect offered")
		}
		knownAt, sessionAt := strings.Index(body, known.Title), strings.Index(body, session.Title)
		if knownAt < 0 || sessionAt < 0 || knownAt > sessionAt {
			t.Errorf("want both open defects, the linked one first: %s", body)
		}
		if _, body := send(http.MethodGet, resultURL+"/fail-search?q="+url.QueryEscape(strings.ToLower(session.Identifier)), nil); !strings.Contains(body, session.Title) || strings.Contains(body, known.Title) {
			t.Errorf("search by identifier: %s", body)
		}

		if status, body := send(http.MethodPost, resultURL+"/status", url.Values{"status": {model.CampaignResultStatusFailed}, "defect_id": {session.ID}}); status != http.StatusOK {
			t.Fatalf("fail with existing defect: %d %s", status, body)
		}
		got, err := e.svc.Testing.ListCampaignResults(ctx, e.admin, pid, camp.ID)
		must(err)
		for _, r := range got {
			if r.TestCaseID == login.ID && (r.Status != model.CampaignResultStatusFailed || r.DefectID != session.ID) {
				t.Errorf("result = %s with %q, want failed with %s", r.Status, r.DefectID, session.ID)
			}
		}
		linkedTo := func(tcID string) map[string]bool {
			t.Helper()
			ds, _, err := e.svc.Backlog.ListLinkedDefects(ctx, e.admin, pid, model.DefectLinkTargetTestCase, tcID)
			must(err)
			ids := map[string]bool{}
			for _, d := range ds {
				ids[d.ID] = true
			}
			return ids
		}
		if ids := linkedTo(login.ID); !ids[session.ID] || !ids[known.ID] || len(ids) != 2 {
			t.Errorf("login test case defects = %v, want %s and %s", ids, session.ID, known.ID)
		}

		// The REST API does the same, by identifier.
		res, err := e.svc.PAT.Create(ctx, e.admin, service.CreatePATInput{Name: "t", Grants: access.FullAccess()})
		must(err)
		r, err := http.NewRequest(http.MethodPatch,
			e.srv.URL+"/api/v1/products/"+pid+"/campaigns/"+camp.ID+"/results/"+resultFor[logout.ID].ID,
			strings.NewReader(`{"status":"failed","defect_id":"`+session.Identifier+`"}`))
		must(err)
		r.Header.Set("Authorization", "Bearer "+res.RawToken)
		r.Header.Set("Content-Type", "application/json")
		apiResp, err := e.client().Do(r)
		must(err)
		if body := readBody(t, apiResp); apiResp.StatusCode != http.StatusOK {
			t.Fatalf("PATCH result: %d %s", apiResp.StatusCode, body)
		}
		if ids := linkedTo(logout.ID); !ids[session.ID] || len(ids) != 1 {
			t.Errorf("logout test case defects = %v, want %s", ids, session.ID)
		}
	})
}
