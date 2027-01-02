// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package cli_test

import (
	"strings"
	"testing"

	"wiekko.net/internal/cli"
	"wiekko.net/internal/cli/ops"
)

// TestE2ETransfer moves items between the products of a repository (FR-180)
// by alias, and reads them by the identifier they had.
func TestE2ETransfer(t *testing.T) {
	e := newTwoProducts(t)
	client := e.products[1].ID
	id := func(args ...string) string {
		t.Helper()
		return decode[struct {
			Identifier string `json:"identifier"`
		}](t, e.mustRun("", append(args, "-o", "json")...).stdout).Identifier
	}
	e.mustRun("", "component", "create", "--name", "Engine")
	defect := id("defect", "create", "--title", "Wrong place", "--component", "Engine")
	task := id("task", "create", "--title", "Chore")
	e.mustRun("", "task", "create", "--title", "Sub-chore", "--parent", task)

	r := e.mustRun("", "transfer", defect, task, "--to", "client", "--dry-run", "-o", "md")
	for _, want := range []string{"Dry run", "Finch", defect, "Sub-chore", "moves with its parent", defect + ": link to component Engine"} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("dry run misses %q:\n%s", want, r.stdout)
		}
	}
	if r := e.mustRun("", "defect", "show", defect, "-o", "md"); strings.Contains(r.stdout, "Moved") {
		t.Error("the dry run moved the defect")
	}
	v := decode[ops.TransferView](t, e.mustRun("", "transfer", defect, task, "--to", "client", "-o", "json").stdout)
	if v.TargetProductID != client || len(v.Items) != 3 || v.DryRun {
		t.Errorf("transfer = %+v", v)
	}

	// Reads follow, writes say where it went.
	d := decode[ops.DefectDetail](t, e.mustRun("", "defect", "show", defect, "-o", "json").stdout)
	if d.Title != "Wrong place" || d.Moved == nil || d.Moved.ProductID != client || len(d.Comments) != 1 {
		t.Errorf("defect by its old identifier = %+v", d)
	}
	if r := e.mustRun("", "req", "show", task, "-o", "md"); !strings.Contains(r.stdout, "Sub-chore") || !strings.Contains(r.stdout, "now in the product Finch") {
		t.Errorf("task by its old identifier:\n%s", r.stdout)
	}
	for _, args := range [][]string{
		{"defect", "status", defect, "Done"}, {"req", "update", task, "--priority", "1"},
		{"defect", "update", defect, "--title", "New"}, {"comment", "add", task, "--body", "Hi"}, {"transfer", defect, "--to", "client"},
	} {
		if r := e.run("", "", args...); r.code != cli.ExitNotFound || !strings.Contains(r.stderr, client) {
			t.Errorf("%v: exit %d, stderr %q", args, r.code, r.stderr)
		}
	}

	for _, args := range [][]string{{"transfer", task}, {"transfer", "--to", "client"}, {"transfer", task, "--to", "clinet"}} {
		if r := e.run("", "", args...); r.code != cli.ExitUsage {
			t.Errorf("%v: exit %d, stderr %q", args, r.code, r.stderr)
		}
	}
	e.mustRun("", "product", "add", "remote", client, "--server", "https://wiekko.example.com")
	if r := e.run("", "", "transfer", task, "--to", "remote"); r.code != cli.ExitUsage || !strings.Contains(r.stderr, "another server") {
		t.Errorf("to another server: exit %d, stderr %q", r.code, r.stderr)
	}

	// And back with the MCP tool.
	s := e.startMCP("mcp")
	text, _ := mustTool(t, s, "transfer_items", map[string]any{"product": "client", "items": []string{d.Identifier}, "to": "server"})
	if !strings.Contains(text, "Transferred to Aviary") {
		t.Errorf("transfer_items:\n%s", text)
	}
	if d := decode[ops.DefectDetail](t, e.mustRun("", "defect", "show", defect, "-o", "json").stdout); d.Moved != nil || d.Identifier != defect {
		t.Errorf("back home: %s, moved %+v", d.Identifier, d.Moved)
	}
}
