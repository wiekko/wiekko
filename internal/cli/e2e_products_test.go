// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package cli_test

// Several products in one repository (FR-175): aliases in .wiekko.json,
// --product on the command line and `product` on every MCP tool.

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"wiekko.net/internal/cli"
	cliconfig "wiekko.net/internal/cli/config"
	"wiekko.net/internal/cli/ops"
)

// newTwoProducts is a repository initialised for Aviary, with the aliases
// "server" (Aviary, the default) and "client" (Finch).
func newTwoProducts(t *testing.T) *e2e {
	e := newE2E(t)
	e.mustRun(e.token+"\n", "login", "--server", e.serverURL)
	e.mustRun("", "init", "--server", e.serverURL, "--product", e.products[0].ID)
	e.mustRun("", "product", "add", "server", e.products[0].ID)
	e.mustRun("", "product", "add", "client", e.products[1].ID)
	return e
}

func (e *e2e) repoFile() cliconfig.Repo {
	e.t.Helper()
	return decode[cliconfig.Repo](e.t, mustRead(e.t, filepath.Join(e.repoDir, cliconfig.RepoFileName)))
}

func defectTitles(t *testing.T, e *e2e, args ...string) string {
	t.Helper()
	var titles []string
	for _, d := range decode[[]struct {
		Title string `json:"title"`
	}](t, e.mustRun("", append([]string{"defect", "list", "-o", "json"}, args...)...).stdout) {
		titles = append(titles, d.Title)
	}
	return strings.Join(titles, ",")
}

func TestE2EProductAliases(t *testing.T) {
	e := newTwoProducts(t)

	e.mustRun("", "defect", "create", "--title", "In the server")
	e.mustRun("", "defect", "create", "--title", "In the client", "--product", "client")
	if got := defectTitles(t, e); got != "In the server" {
		t.Errorf("default product's defects = %q", got)
	}
	if got := defectTitles(t, e, "--product", "CLIENT"); got != "In the client" {
		t.Errorf("client's defects = %q", got)
	}
	e.mustRun("", "doc", "create", "--title", "Client protocol", "--body", "Frames", "--product", "client")
	if r := e.mustRun("", "doc", "show", "DOC-1", "--product", "client"); !strings.Contains(r.stdout, "Frames") {
		t.Errorf("client's document = %q", r.stdout)
	}
	if r := e.run("", "", "doc", "show", "DOC-1"); r.code != cli.ExitNotFound {
		t.Errorf("client's document in the default product: exit %d", r.code)
	}

	r := e.run("", "", "defect", "create", "--title", "x", "--product", "clinet")
	if r.code != cli.ExitUsage || !strings.Contains(r.stderr, "client, server") {
		t.Errorf("unknown alias: exit %d, stderr %q", r.code, r.stderr)
	}

	// The environment takes aliases too.
	e.env[cliconfig.EnvProduct] = "client"
	if got := defectTitles(t, e); got != "In the client" {
		t.Errorf("defects with %s=client = %q", cliconfig.EnvProduct, got)
	}
	delete(e.env, cliconfig.EnvProduct)

	e.mustRun("", "product", "default", "client")
	if got := defectTitles(t, e); got != "In the client" {
		t.Errorf("defects after changing the default = %q", got)
	}
	if repo := e.repoFile(); repo.Product != e.products[1].ID || len(repo.Products) != 2 {
		t.Errorf(".wiekko.json = %+v", repo)
	}
}

func TestE2EProductCommands(t *testing.T) {
	e := newE2E(t)
	e.mustRun(e.token+"\n", "login", "--server", e.serverURL)
	if r := e.run("", "", "product", "add", "client", e.products[1].ID); r.code != cli.ExitUsage || !strings.Contains(r.stderr, "wiekko init") {
		t.Fatalf("add without a file: exit %d, stderr %q", r.code, r.stderr)
	}
	e.mustRun("", "init", "--server", e.serverURL, "--product", e.products[0].ID)
	if repo := e.repoFile(); repo.Products != nil {
		t.Errorf("init wrote aliases: %+v", repo)
	}
	e.mustRun("", "product", "add", "client", e.products[1].ID)

	items := decode[[]ops.ConfiguredProduct](t, e.mustRun("", "product", "list", "-o", "json").stdout)
	if len(items) != 2 || items[0].Alias != "" || !items[0].Default || !items[0].InUse || items[1].Alias != "client" || items[1].Default || items[1].InUse {
		t.Fatalf("product list = %+v", items)
	}

	const missing = "99999999-9999-4999-8999-999999999999"
	for _, c := range []struct {
		args []string
		code int
		msg  string
	}{
		{[]string{"default", "client"}, cli.ExitUsage, "would be lost"}, // Aviary has no alias yet
		{[]string{"add", "Client", e.products[0].ID}, cli.ExitUsage, "already exists"},
		{[]string{"add", "a b", e.products[0].ID}, cli.ExitUsage, "invalid alias"},
		{[]string{"add", "x", "Finch"}, cli.ExitUsage, "not a product ID"},
		{[]string{"add", "x", missing}, cli.ExitNotFound, missing},
		{[]string{"add", "x"}, cli.ExitUsage, "Finch"}, // no terminal: lists the choices
		{[]string{"default", "x"}, cli.ExitUsage, "client"},
		{[]string{"remove", "x"}, cli.ExitUsage, "client"},
	} {
		if r := e.run("", "", append([]string{"product"}, c.args...)...); r.code != c.code || !strings.Contains(r.stderr, c.msg) {
			t.Errorf("product %v: exit %d, stderr %q", c.args, r.code, r.stderr)
		}
	}
	if repo := e.repoFile(); repo.Product != e.products[0].ID || len(repo.Products) != 1 {
		t.Errorf("a refused command changed the file: %+v", repo)
	}

	// init --force replaces the default and keeps the aliases.
	e.mustRun("", "init", "--force", "--server", e.serverURL, "--product", e.products[1].ID)
	if repo := e.repoFile(); repo.Product != e.products[1].ID || repo.Products["client"].Product != e.products[1].ID {
		t.Errorf("after init --force: %+v", repo)
	}
	e.mustRun("", "product", "remove", "CLIENT")
	if repo := e.repoFile(); repo.Product != e.products[1].ID || len(repo.Products) != 0 {
		t.Errorf("after remove: %+v", repo)
	}
}

// An alias on another server uses that server's stored token and never the
// one from the environment.
func TestE2EProductOnAnotherServer(t *testing.T) {
	e, other := newTwoProducts(t), newE2E(t)
	otherID := other.products[0].ID

	r := e.mustRun("", "product", "add", "partner", otherID, "--server", other.serverURL, "-o", "json")
	if !strings.Contains(r.stderr, "not checked") {
		t.Errorf("add without a login: stderr %q", r.stderr)
	}
	for _, p := range decode[[]ops.ConfiguredProduct](t, r.stdout) {
		if p.InUse != (p.Alias == "server") {
			t.Errorf("after adding partner: %+v", p)
		}
	}
	e.env[cliconfig.EnvToken] = e.token
	if r := e.run("", "", "context", "--product", "partner"); r.code != cli.ExitUsage || !strings.Contains(r.stderr, "wiekko login --server "+other.serverURL) {
		t.Errorf("without a login: exit %d, stderr %q", r.code, r.stderr)
	}
	e.mustRun(other.token+"\n", "login", "--product", "partner")
	e.mustRun("", "context", "--product", "partner")
	e.mustRun("", "context")

	e.env[cliconfig.EnvServer] = e.serverURL
	if r := e.run("", "", "context", "--product", "partner"); r.code != cli.ExitUsage || !strings.Contains(r.stderr, cliconfig.EnvServer) {
		t.Errorf("contradicting server: exit %d, stderr %q", r.code, r.stderr)
	}
}

func TestE2EMCPProducts(t *testing.T) {
	e := newTwoProducts(t)
	s := e.startMCP("mcp")

	tools, err := s.ListTools(context.Background(), &sdk.ListToolsParams{})
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range tools.Tools {
		props, _ := generic(t, tool.InputSchema).(map[string]any)["properties"].(map[string]any)
		if _, ok := props["product"]; ok != (tool.Name != "list_products") {
			t.Errorf("%s: product parameter = %v", tool.Name, ok)
		}
	}

	text, got := mustTool(t, s, "list_products", nil)
	if items := got.(map[string]any)["items"].([]any); len(items) != 2 || !strings.Contains(text, "client") {
		t.Errorf("list_products = %s", text)
	}

	mustTool(t, s, "create_defect", map[string]any{"title": "Cross-filed", "product": "client"})
	mustTool(t, s, "create_document", map[string]any{"title": "Client protocol", "body": "Frames", "product": "client"})
	if text, _ := mustTool(t, s, "get_document", map[string]any{"ref": "DOC-1", "product": "client"}); !strings.Contains(text, "Frames") {
		t.Errorf("get_document = %s", text)
	}
	if text, _ := mustTool(t, s, "list_defects", map[string]any{"product": "client"}); !strings.Contains(text, "Cross-filed") {
		t.Errorf("client's defects = %s", text)
	}
	// The choice does not stick: the next call is back at the default.
	if text, _ := mustTool(t, s, "list_defects", nil); strings.Contains(text, "Cross-filed") {
		t.Errorf("default product's defects = %s", text)
	}
	if res := callTool(t, s, "create_defect", map[string]any{"title": "x", "product": "clinet"}); !res.IsError || !strings.Contains(toolText(res), "client, server") {
		t.Errorf("unknown alias = %s", toolText(res))
	}
}
