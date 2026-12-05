package cli_test

// Editing every defect field the REST API supports (DF-12): criticality and
// the planning fields from the CLI, update_defect in MCP. Aviary estimates
// in story points; its milestones include "1.0 Public Launch", its active
// sprint is "Sprint 13", its runtime environments include "iOS 17".

import (
	"testing"

	"wiekko.net/internal/cli"
	"wiekko.net/internal/cli/ops"
)

func TestE2EDefectUpdateFields(t *testing.T) {
	e := newAviary(t)
	update := func(args ...string) ops.DefectDetail {
		t.Helper()
		return decode[ops.DefectDetail](t, e.mustRun("", append(append([]string{"defect", "update"}, args...), "-o", "json")...).stdout)
	}
	d := decode[ops.DefectDetail](t, e.mustAs("bo", "", "defect", "create", "--title", "Map tiles flicker", "-o", "json").stdout)

	d = update(d.Identifier, "--criticality", "High", "--milestone", "1.0 public launch", "--sprint", "current",
		"--environment", "iOS 17", "--estimation", "5")
	if d.Criticality != "high" || d.Milestone != "1.0 Public Launch" || d.Sprint != "Sprint 13" ||
		d.Environment != "iOS 17" || d.Estimation != "5" {
		t.Fatalf("after update = %+v", d)
	}
	if d.Title != "Map tiles flicker" {
		t.Errorf("an omitted field changed: title %q", d.Title)
	}
	// Empty values clear the planning fields; criticality stays.
	d = update(d.Identifier, "--milestone", "", "--sprint", "", "--environment", "", "--estimation", "")
	if d.Milestone != "" || d.Sprint != "" || d.Environment != "" || d.Estimation != "" || d.Criticality != "high" {
		t.Fatalf("after clearing = %+v", d)
	}

	// Bad values are refused before anything is sent.
	for _, c := range []struct {
		args []string
		code int
	}{
		{[]string{"--criticality", "urgent"}, cli.ExitUsage},
		{[]string{"--estimation", "4"}, cli.ExitUsage}, // not a story point
		{[]string{"--milestone", "9.9 Mars"}, cli.ExitNotFound},
		{[]string{"--sprint", "Sprint 99"}, cli.ExitNotFound},
		{[]string{"--environment", "Windows 95"}, cli.ExitNotFound},
		{[]string{"--criticality", "low", "--sprint", "Sprint 99"}, cli.ExitNotFound},
	} {
		if r := e.run("", "", append([]string{"defect", "update", d.Identifier}, c.args...)...); r.code != c.code {
			t.Errorf("%v: exit %d, want %d (%s)", c.args, r.code, c.code, r.stderr)
		}
	}
	if got := decode[ops.DefectDetail](t, e.mustRun("", "defect", "show", d.Identifier, "-o", "json").stdout); got.Criticality != "high" {
		t.Errorf("a refused update changed the criticality to %q", got.Criticality)
	}
	wantForbidden(t, "developer changing a defect's sprint", e.as("cy", "", "defect", "update", d.Identifier, "--sprint", "Sprint 14"))
	wantForbidden(t, "tester changing a defect's criticality", e.as("bo", "", "defect", "update", d.Identifier, "--criticality", "low"))
}

func TestE2EMCPUpdateDefect(t *testing.T) {
	e := newAviary(t)
	s := e.startMCP("mcp")
	_, got := mustTool(t, s, "create_defect", map[string]any{"title": "Via MCP"})
	ident := got.(map[string]any)["identifier"]

	_, got = mustTool(t, s, "update_defect", map[string]any{
		"ref": ident, "title": "Renamed", "description": "Steps", "criticality": "critical", "priority": 2,
	})
	d := got.(map[string]any)
	if d["title"] != "Renamed" || d["description"] != "Steps" || d["criticality"] != "critical" || d["priority"] != float64(2) {
		t.Fatalf("update_defect = %v", d)
	}
	_, got = mustTool(t, s, "update_defect", map[string]any{"ref": ident, "priority": 0})
	if d = got.(map[string]any); d["priority"] != float64(0) || d["title"] != "Renamed" {
		t.Fatalf("update_defect clearing the priority = %v", d)
	}
	if res := callTool(t, s, "update_defect", map[string]any{"ref": ident}); !res.IsError {
		t.Error("update_defect without changes succeeded")
	}
	if res := callTool(t, s, "update_defect", map[string]any{"ref": ident, "criticality": "urgent"}); !res.IsError {
		t.Error("update_defect accepted criticality urgent")
	}
}
