package cli_test

// Manual test cases and testing campaigns from the CLI and MCP (DF-8),
// against the seeded Aviary product: its active campaign is "Sprint 13
// Verification", its runtime environments include "iOS 17" and "Android 14".

import (
	"strings"
	"testing"

	"wiekko.net/internal/cli"
	"wiekko.net/internal/cli/ops"
)

func resultsOf(d ops.CampaignDetail, shortID string) []ops.ResultView {
	var out []ops.ResultView
	for _, r := range d.Results {
		if r.TestCase != nil && r.TestCase.Identifier == shortID {
			out = append(out, r)
		}
	}
	return out
}

func TestE2EManualTestCasesAndCampaigns(t *testing.T) {
	e := newAviary(t)
	campaign := func(user string, args ...string) ops.CampaignDetail {
		t.Helper()
		args = append(args, "-o", "json")
		if user == "" {
			return decode[ops.CampaignDetail](t, e.mustRun("", args...).stdout)
		}
		return decode[ops.CampaignDetail](t, e.mustAs(user, "", args...).stdout)
	}
	reqs := decode[[]ops.RequirementSummary](t, e.mustRun("", "req", "list", "--kind", "requirement", "-o", "json").stdout)

	// Manual test cases (developer), one per environment and one without.
	tc1 := decode[ops.TestCaseDetail](t, e.mustAs("cy", "", "test", "create", "--title", "Log a sighting offline",
		"--body", "1. Go offline\n2. Log a sighting", "--env", "iOS 17,android 14", "--req", reqs[0].Identifier, "-o", "json").stdout)
	if tc1.Mode != "manual" || len(tc1.Environments) != 2 || !hasCoverage(tc1.Requirements, reqs[0].Identifier) {
		t.Fatalf("created test case = %+v", tc1)
	}
	tc2 := decode[ops.TestCaseDetail](t, e.mustAs("cy", "", "test", "create", "--title", "Export a list", "-o", "json").stdout)
	tc2 = decode[ops.TestCaseDetail](t, e.mustAs("cy", "", "test", "link", tc2.ShortID, "--env", "iOS 17", "-o", "json").stdout)
	if len(tc2.Environments) != 1 {
		t.Fatalf("environments after link = %v", tc2.Environments)
	}
	tc2 = decode[ops.TestCaseDetail](t, e.mustAs("cy", "", "test", "unlink", tc2.ShortID, "--env", "iOS 17", "-o", "json").stdout)
	if len(tc2.Environments) != 0 {
		t.Fatalf("environments after unlink = %v", tc2.Environments)
	}
	if r := e.as("cy", "", "test", "create", "--title", "Bad env", "--env", "Windows 95"); r.code != cli.ExitNotFound {
		t.Errorf("unknown environment: exit %d, want %d", r.code, cli.ExitNotFound)
	}
	wantForbidden(t, "tester creating a test case", e.as("bo", "", "test", "create", "--title", "Nope"))

	// A draft campaign (owner): one pending result per test case and environment.
	const name = "Release 2 Acceptance"
	d := campaign("", "campaign", "create", "--name", name, "--body", "Manual checks", "--starts", "2026-12-01",
		"--ends", "2026-12-31", "--test", tc1.ShortID+","+tc2.ShortID)
	if d.Status != "draft" || len(d.Results) != 3 || d.Description != "Manual checks" || !strings.HasPrefix(d.StartsAt, "2026-12-01") {
		t.Fatalf("created campaign = %+v", d)
	}
	for _, r := range d.Results {
		if r.Status != "pending" || r.ID == "" {
			t.Errorf("new result = %+v", r)
		}
	}
	list := decode[[]ops.CampaignView](t, e.mustRun("", "campaign", "list", "-o", "json").stdout)
	if len(list) < 2 || list[0].Status != "active" || !hasCampaign(list, name) {
		t.Fatalf("campaign list = %+v", list)
	}
	if d = campaign("", "campaign", "update", "Release", "2", "Acceptance", "--ends", ""); d.EndsAt != "" || d.StartsAt == "" {
		t.Fatalf("after clearing the end date: %q – %q", d.StartsAt, d.EndsAt)
	}

	// Scope: remove, re-add, adding twice changes nothing.
	if d = campaign("", "campaign", "remove", name, "--test", tc2.ShortID); len(d.Results) != 2 {
		t.Fatalf("results after remove = %d", len(d.Results))
	}
	if r := e.run("", "", "campaign", "remove", name, "--test", tc2.ShortID); r.code != cli.ExitUsage {
		t.Errorf("removing a test case not in scope: exit %d, want %d", r.code, cli.ExitUsage)
	}
	for range 2 {
		d = campaign("", "campaign", "add", name, "--test", tc2.ShortID)
	}
	if len(d.Results) != 3 {
		t.Fatalf("results after adding twice = %d", len(d.Results))
	}

	// Only one campaign can be active; closing one with pending results needs --force.
	if r := e.run("", "", "campaign", "activate", name); r.code != cli.ExitAPI {
		t.Errorf("activating a second campaign: exit %d, want %d (%s)", r.code, cli.ExitAPI, r.stderr)
	}
	if r := e.run("", "", "campaign", "close"); r.code != cli.ExitAPI || !strings.Contains(r.stderr, "force") {
		t.Errorf("closing with pending results: exit %d, stderr %q", r.code, r.stderr)
	}
	if d = campaign("", "campaign", "close", "Sprint 13 Verification", "--force"); d.Status != "closed" {
		t.Fatalf("closed campaign status = %q", d.Status)
	}
	if d = campaign("", "campaign", "activate", name); d.Status != "active" {
		t.Fatalf("activated campaign status = %q", d.Status)
	}
	if r := e.run("", "", "campaign", "add", name, "--test", tc1.ShortID); r.code != cli.ExitAPI {
		t.Errorf("changing an active campaign's scope: exit %d, want %d", r.code, cli.ExitAPI)
	}

	// Results (tester), in the active campaign by default.
	if r := e.as("bo", "", "campaign", "result", tc1.ShortID, "passed"); r.code != cli.ExitUsage || !strings.Contains(r.stderr, "environments") {
		t.Errorf("result without an environment: exit %d, stderr %q", r.code, r.stderr)
	}
	d = campaign("bo", "campaign", "result", tc1.ShortID, "Passed", "--env", "iOS 17")
	if r := e.as("bo", "", "campaign", "result", tc1.ShortID, "failed", "--env", "Android 14"); r.code != cli.ExitUsage {
		t.Errorf("failed without a defect: exit %d, want %d", r.code, cli.ExitUsage)
	}
	if r := e.as("bo", "", "campaign", "result", tc1.ShortID, "great", "--env", "Android 14"); r.code != cli.ExitUsage {
		t.Errorf("unknown status: exit %d, want %d", r.code, cli.ExitUsage)
	}
	df := decode[ops.DefectDetail](t, e.mustAs("bo", "", "defect", "create", "--title", "Sighting lost offline", "-o", "json").stdout)
	df2 := decode[ops.DefectDetail](t, e.mustAs("bo", "", "defect", "create", "--title", "Upload never retried", "-o", "json").stdout)
	d = campaign("bo", "campaign", "result", tc1.ShortID, "failed", "--env", "Android 14", "--defect", df.Identifier+","+df2.Identifier, "--campaign", name)
	if r := e.mustRun("", "campaign", "show", name); !strings.Contains(r.stdout, df.Identifier+", "+df2.Identifier) {
		t.Errorf("campaign show lists not both defects: %s", r.stdout)
	}
	d = campaign("bo", "campaign", "result", tc2.ShortID, "blocked")
	got := map[string]string{}
	for _, r := range d.Results {
		got[r.TestCase.Identifier+" "+r.Environment] = r.Status
		for _, d := range r.Defects {
			got[r.TestCase.Identifier+" "+r.Environment] += " " + d.Identifier
		}
	}
	want := map[string]string{
		tc1.ShortID + " iOS 17":     "passed",
		tc1.ShortID + " Android 14": "failed " + df.Identifier + " " + df2.Identifier,
		tc2.ShortID + " ":           "blocked",
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("result %q = %q, want %q", k, got[k], v)
		}
	}
	if d.Verdict != "incomplete" || d.Counts["passed"] != 1 || d.Counts["failed"] != 1 {
		t.Errorf("verdict %q, counts %v", d.Verdict, d.Counts)
	}
	if md := e.mustRun("", "campaign", "show", "-o", "md").stdout; !strings.Contains(md, df.Identifier) || !strings.Contains(md, "Android 14") {
		t.Errorf("campaign show markdown:\n%s", md)
	}
	wantForbidden(t, "viewer recording a result", e.as("ada", "", "campaign", "result", tc2.ShortID, "passed"))
	wantForbidden(t, "developer creating a campaign", e.as("cy", "", "campaign", "create", "--name", "Nope", "--test", tc2.ShortID))

	// Close, then nothing changes any more.
	if d = campaign("", "campaign", "close", "--force"); d.Status != "closed" {
		t.Fatalf("status after close = %q", d.Status)
	}
	if r := e.run("", "", "campaign", "update", name, "--body", "x"); r.code != cli.ExitAPI {
		t.Errorf("updating a closed campaign: exit %d, want %d", r.code, cli.ExitAPI)
	}
	if r := e.run("", "", "campaign", "show"); r.code != cli.ExitUsage {
		t.Errorf("campaign show without an active campaign: exit %d, want %d", r.code, cli.ExitUsage)
	}

	// Input errors.
	for _, args := range [][]string{
		{"campaign", "create", "--name", "No tests"},
		{"campaign", "create", "--name", "Bad date", "--test", tc2.ShortID, "--starts", "next week"},
		{"campaign", "update", name},
		{"campaign", "add", name},
		{"campaign", "result", tc2.ShortID},
		{"test", "create", "--body", "no title"},
	} {
		if r := e.run("", "", args...); r.code != cli.ExitUsage {
			t.Errorf("%v: exit %d, want %d (%s)", args, r.code, cli.ExitUsage, r.stderr)
		}
	}
	if r := e.run("", "", "campaign", "show", "No such campaign"); r.code != cli.ExitNotFound {
		t.Errorf("unknown campaign: exit %d, want %d", r.code, cli.ExitNotFound)
	}

	// Deletions need --yes; campaigns keep the results of a deleted test case.
	draft := campaign("", "campaign", "create", "--name", "Scratch", "--test", tc2.ShortID)
	if r := e.run("", "", "campaign", "delete", "Scratch"); r.code != cli.ExitUsage || !strings.Contains(r.stderr, "--yes") {
		t.Errorf("delete without --yes: exit %d, stderr %q", r.code, r.stderr)
	}
	e.mustRun("", "campaign", "delete", "Scratch", "--yes")
	if r := e.run("", "", "campaign", "show", draft.ID); r.code != cli.ExitNotFound {
		t.Errorf("campaign show after delete: exit %d, want %d", r.code, cli.ExitNotFound)
	}
	e.mustAs("cy", "", "test", "delete", tc2.ShortID, "--yes")
	if r := e.run("", "", "test", "show", tc2.ShortID); r.code != cli.ExitNotFound {
		t.Errorf("test show after delete: exit %d, want %d", r.code, cli.ExitNotFound)
	}
	d = campaign("", "campaign", "show", name)
	if rs := resultsOf(d, ""); len(rs) != 1 || !strings.Contains(rs[0].TestCase.Title, "(deleted)") {
		t.Errorf("results of the deleted test case = %+v", rs)
	}
}

func hasCampaign(list []ops.CampaignView, name string) bool {
	for _, c := range list {
		if c.Name == name {
			return true
		}
	}
	return false
}

func TestE2EMCPCampaigns(t *testing.T) {
	e := newAviary(t)
	s := e.startMCP("mcp")
	obj := func(v any) map[string]any { return v.(map[string]any) }

	_, got := mustTool(t, s, "create_test_case", map[string]any{
		"title": "Log a sighting offline", "environments": []string{"iOS 17"},
	})
	tc := obj(got)
	short := tc["short_id"].(string)
	if tc["mode"] != "manual" {
		t.Fatalf("create_test_case = %v", tc)
	}
	_, got = mustTool(t, s, "update_test_case", map[string]any{"ref": short, "description": "1. Go offline"})
	if obj(got)["description"] != "1. Go offline" {
		t.Fatalf("update_test_case = %v", got)
	}

	_, got = mustTool(t, s, "create_campaign", map[string]any{"name": "Via MCP", "test_cases": []string{short}})
	if c := obj(got); c["status"] != "draft" || len(c["results"].([]any)) != 1 {
		t.Fatalf("create_campaign = %v", c)
	}
	_, got = mustTool(t, s, "update_campaign", map[string]any{"campaign": "Via MCP", "description": "Smoke test"})
	if obj(got)["description"] != "Smoke test" {
		t.Fatalf("update_campaign = %v", got)
	}
	_, got = mustTool(t, s, "add_campaign_test_cases", map[string]any{"campaign": "Via MCP", "test_cases": []string{short}})
	if len(obj(got)["results"].([]any)) != 1 {
		t.Fatalf("add_campaign_test_cases = %v", got)
	}
	_, got = mustTool(t, s, "list_campaigns", map[string]any{})
	if items := obj(got)["items"].([]any); len(items) < 2 {
		t.Fatalf("list_campaigns = %v", got)
	}

	// The seeded campaign is active; closing it with pending results needs force.
	if res := callTool(t, s, "close_campaign", map[string]any{}); !res.IsError || !strings.Contains(toolText(res), "force") {
		t.Errorf("close_campaign without force: error %v, %s", res.IsError, toolText(res))
	}
	mustTool(t, s, "close_campaign", map[string]any{"force": true})
	_, got = mustTool(t, s, "activate_campaign", map[string]any{"campaign": "Via MCP"})
	if obj(got)["status"] != "active" {
		t.Fatalf("activate_campaign = %v", got)
	}
	_, got = mustTool(t, s, "record_test_result", map[string]any{"test_case": short, "status": "passed"})
	if c := obj(got); c["verdict"] != "passed" {
		t.Fatalf("record_test_result = %v", c)
	}
	_, got = mustTool(t, s, "get_campaign", map[string]any{})
	if obj(got)["name"] != "Via MCP" {
		t.Fatalf("get_campaign = %v", got)
	}
	_, got = mustTool(t, s, "close_campaign", map[string]any{})
	if obj(got)["status"] != "closed" {
		t.Fatalf("close_campaign = %v", got)
	}
}
