// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package router

import (
	"context"
	"database/sql"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"testing"

	"wiekko.net/internal/database/dbtest"
	"wiekko.net/internal/model"
	"wiekko.net/internal/service"
)

// cardTitle matches the title of a board or planning card.
var cardTitle = regexp.MustCompile(`(?:Backlog|Sprint): [a-z0-9 ]+`)

// TestBoardsAndPlanningMixDefectsIntoTheOrder covers DF-13: the merged boards
// and both sprint planning lists show requirements, tasks and defects in one
// order (priority, creation, number) instead of all defects last.
func TestBoardsAndPlanningMixDefectsIntoTheOrder(t *testing.T) {
	dbtest.Each(t, func(t *testing.T, driver string, db *sql.DB) {
		e := newAccountEnv(t, driver, db)
		ctx := context.Background()
		pid := e.product.ID
		sprint, err := e.svc.Milestone.CreateSprint(ctx, e.admin, service.CreateSprintInput{
			ProductID: pid, Name: "Sprint 1", StartDate: "2026-01-01T00:00:00Z", EndDate: "2026-01-14T00:00:00Z"})
		if err != nil {
			t.Fatal(err)
		}

		// Created in this order, so the numbers rise; the timestamps are set
		// below and disagree with the numbers for "oldest".
		items := []struct {
			kind, title string
			priority    int
			created     string
		}{
			{model.RequirementKindRequirement, "unset req", 0, "2026-01-02T00:00:00Z"},
			{"defect", "unset defect", 0, "2026-01-02T00:00:00Z"},
			{model.RequirementKindTask, "unset task", 0, "2026-01-02T00:00:00Z"},
			{"defect", "unset oldest defect", 0, "2026-01-01T00:00:00Z"},
			{model.RequirementKindRequirement, "p2 req", 2, "2026-01-01T00:00:00Z"},
			{"defect", "p1 defect", 1, "2026-01-03T00:00:00Z"},
		}
		want := []string{"p1 defect", "p2 req", "unset oldest defect", "unset req", "unset defect", "unset task"}

		for side, sprintID := range map[string]string{"Backlog: ": "", "Sprint: ": sprint.ID} {
			for _, it := range items {
				title, table := side+it.title, "requirements"
				if it.kind == "defect" {
					table = "defects"
					_, err = e.svc.Backlog.CreateDefect(ctx, e.admin, service.CreateDefectInput{
						ProductID: pid, Title: title, Criticality: "low", Priority: it.priority, SprintID: sprintID})
				} else {
					_, err = e.svc.Backlog.CreateRequirement(ctx, e.admin, service.CreateRequirementInput{
						ProductID: pid, Kind: it.kind, Title: title, Priority: it.priority, SprintID: sprintID})
				}
				if err != nil {
					t.Fatal(err)
				}
				if _, err := db.ExecContext(ctx, `UPDATE `+table+` SET created_at = '`+it.created+`' WHERE title = '`+title+`'`); err != nil {
					t.Fatal(err)
				}
			}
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
		check := func(name, path string, sides ...string) {
			t.Helper()
			req, err := http.NewRequest(http.MethodGet, e.srv.URL+"/products/"+pid+path, nil)
			if err != nil {
				t.Fatal(err)
			}
			req.AddCookie(cookie)
			resp, err := e.client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			body := readBody(t, resp)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("%s: status %d", name, resp.StatusCode)
			}
			titles := cardTitle.FindAllString(body, -1)
			for _, side := range sides {
				var got []string
				for _, title := range titles {
					if len(title) > len(side) && title[:len(side)] == side {
						got = append(got, title[len(side):])
					}
				}
				if !slices.Equal(got, want) {
					t.Errorf("%s, %sgot %q, want %q", name, side, got, want)
				}
			}
		}

		check("kanban board", "/board", "Backlog: ", "Sprint: ")

		scrum := model.WorkflowModeScrum
		if _, err := e.svc.Product.Update(ctx, e.admin, pid, service.UpdateProductInput{WorkflowMode: &scrum}); err != nil {
			t.Fatal(err)
		}
		check("sprint board", "/sprints/"+sprint.ID+"/tabs/board", "Sprint: ")
		check("sprint planning", "/sprints/"+sprint.ID+"/tabs/planning", "Backlog: ", "Sprint: ")
	})
}
