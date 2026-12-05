package cli_test

// Editing the texts of requirements, tasks, defects and test cases from the
// CLI and MCP (DF-7): title, description and definition of done.

import (
	"testing"

	"wiekko.net/internal/cli"
	"wiekko.net/internal/cli/ops"
)

func TestE2EUpdateTexts(t *testing.T) {
	e := newAviary(t)
	req := func(stdin string, args ...string) ops.RequirementDetail {
		t.Helper()
		return decode[ops.RequirementDetail](t, e.mustRun(stdin, append(args, "-o", "json")...).stdout)
	}

	// Requirements: title, description from stdin, definition of done.
	r := req("", "req", "create", "--kind", "requirement", "--title", "Old title", "--body", "Old text", "--dod", "- old")
	r = req("New *description*\n\nwith two paragraphs.\n", "req", "update", r.Identifier,
		"--title", "  New title ", "--body-file", "-", "--dod", "- tests pass")
	if r.Title != "New title" || r.Description != "New *description*\n\nwith two paragraphs.\n" || r.DefinitionOfDone != "- tests pass" {
		t.Fatalf("updated requirement = %q / %q / %q", r.Title, r.Description, r.DefinitionOfDone)
	}
	// Only the given texts change; an empty --body clears the description.
	r = req("", "req", "update", r.Identifier, "--body", "")
	if r.Description != "" || r.Title != "New title" || r.DefinitionOfDone != "- tests pass" {
		t.Fatalf("after clearing the description = %q / %q / %q", r.Title, r.Description, r.DefinitionOfDone)
	}
	task := req("", "task", "create", "--title", "A task", "--parent", r.Identifier)
	if task = req("", "task", "update", task.Identifier, "--body", "Task text"); task.Description != "Task text" || task.Parent == nil {
		t.Fatalf("updated task = %q, parent %+v", task.Description, task.Parent)
	}

	// Defects (owner).
	d := decode[ops.DefectDetail](t, e.mustAs("bo", "", "defect", "create", "--title", "Crash", "--body", "Steps?", "-o", "json").stdout)
	d = decode[ops.DefectDetail](t, e.mustRun("", "defect", "update", d.Identifier, "--title", "Crash on start", "--body", "1. Start it", "-o", "json").stdout)
	if d.Title != "Crash on start" || d.Description != "1. Start it" {
		t.Fatalf("updated defect = %q / %q", d.Title, d.Description)
	}

	// Test cases (developer).
	tests := decode[[]ops.TestCaseSummary](t, e.mustRun("", "test", "list", "--automatic", "-o", "json").stdout)
	if len(tests) == 0 {
		t.Fatal("seed has no automatic test cases")
	}
	tc := decode[ops.TestCaseDetail](t, e.mustAs("cy", "", "test", "update", tests[0].TestIdentifier,
		"--title", "Renamed test", "--body", "What it checks", "-o", "json").stdout)
	if tc.Title != "Renamed test" || tc.Description != "What it checks" || tc.TestIdentifier != tests[0].TestIdentifier {
		t.Fatalf("updated test case = %+v", tc)
	}

	// Usage errors: nothing to change, an empty title, both text sources.
	for _, args := range [][]string{
		{"req", "update", r.Identifier},
		{"req", "update", r.Identifier, "--title", " "},
		{"req", "update", r.Identifier, "--body", "x", "--body-file", "-"},
		{"defect", "update", d.Identifier, "--title", ""},
		{"test", "update", tests[0].TestIdentifier},
		{"test", "update", tests[0].TestIdentifier, "--title", ""},
	} {
		if res := e.run("", "", args...); res.code != cli.ExitUsage {
			t.Errorf("%v: exit %d, want %d (%s)", args, res.code, cli.ExitUsage, res.stderr)
		}
	}
	// Roles are the server's.
	wantForbidden(t, "developer editing a requirement", e.as("cy", "", "req", "update", r.Identifier, "--body", "x"))
	wantForbidden(t, "tester editing a defect", e.as("bo", "", "defect", "update", d.Identifier, "--body", "x"))
	wantForbidden(t, "tester editing a test case", e.as("bo", "", "test", "update", tests[0].TestIdentifier, "--body", "x"))
	if res := e.run("", "", "test", "update", "NoSuchTest", "--body", "x"); res.code != cli.ExitNotFound {
		t.Errorf("update of an unknown test case: exit %d, want %d", res.code, cli.ExitNotFound)
	}
	if r = req("", "req", "show", r.Identifier); r.Description != "" || r.Title != "New title" {
		t.Errorf("requirement after refusals = %q / %q", r.Title, r.Description)
	}
}

func TestE2EMCPUpdateTexts(t *testing.T) {
	e := newAviary(t)
	s := e.startMCP("mcp")

	_, got := mustTool(t, s, "create_backlog_item", map[string]any{"kind": "requirement", "title": "Via MCP"})
	ident := got.(map[string]any)["identifier"]
	_, got = mustTool(t, s, "update_backlog_item", map[string]any{
		"ref": ident, "title": "Renamed", "description": "New text", "definition_of_done": "- done",
	})
	item := got.(map[string]any)
	if item["title"] != "Renamed" || item["description"] != "New text" || item["definition_of_done"] != "- done" {
		t.Fatalf("update_backlog_item = %v", item)
	}
}
