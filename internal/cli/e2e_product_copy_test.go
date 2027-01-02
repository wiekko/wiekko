// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package cli_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"wiekko.net/internal/cli"
	cliconfig "wiekko.net/internal/cli/config"
)

// TestE2EProductMove moves a product to another server and keeps working in
// the same repository after changing only the server's address (FR-179).
func TestE2EProductMove(t *testing.T) {
	from, to := newSeededE2E(t), newEnv(t, false)
	from.env[cliconfig.EnvToken] = from.token
	to.env[cliconfig.EnvToken] = to.token
	aviary := ""
	for _, p := range from.products {
		if p.Name == "Aviary" {
			aviary = p.ID
		}
	}
	from.mustRun("", "init", "--server", from.serverURL, "--product", aviary)
	before := from.mustRun("", "req", "list", "-o", "json").stdout

	file := filepath.Join(t.TempDir(), "a.zip")
	r := from.mustRun("", "product", "export", file)
	if !strings.Contains(r.stdout, "keep it safe") || !strings.Contains(r.stdout, file) {
		t.Errorf("export says %q", r.stdout)
	}
	if r := from.run("", "", "product", "export", file); r.code != cli.ExitUsage || !strings.Contains(r.stderr, "already exists") {
		t.Errorf("export over a file: exit %d, %q", r.code, r.stderr)
	}
	// A failed export leaves no file.
	from.env[cliconfig.EnvToken] = from.tokens["cy"]
	dir := t.TempDir()
	if r := from.run("", "", "product", "export", filepath.Join(dir, "b.zip")); r.code != cli.ExitAPI {
		t.Errorf("export by a developer: exit %d, %q", r.code, r.stderr)
	}
	if left, _ := os.ReadDir(dir); len(left) != 0 {
		t.Errorf("a failed export left %v", left)
	}
	from.env[cliconfig.EnvToken] = from.token

	args := []string{"product", "import", file, "--server", to.serverURL}
	if r := to.run("", "", args...); r.code != cli.ExitAPI || !strings.Contains(r.stderr, "another product is named") {
		t.Errorf("name taken: exit %d, %q", r.code, r.stderr)
	}
	to.mustRun("", "api", "DELETE", "/products/"+to.products[0].ID, "--server", to.serverURL)
	if r := to.run("", "", args...); r.code != cli.ExitAPI || !strings.Contains(r.stderr, "ada, bo, cy") || !strings.Contains(r.stderr, "--user") {
		t.Errorf("unknown users: exit %d, %q", r.code, r.stderr)
	}
	if r := to.run("", "", append(args, "--user", "ada")...); r.code != cli.ExitUsage {
		t.Errorf("bad mapping: exit %d, %q", r.code, r.stderr)
	}
	r = to.mustRun("", append(args, "--user", "ada=root", "--user", "bo=root", "--user", "cy=root")...)
	if !strings.Contains(r.stdout, "Imported Aviary ("+aviary+")") || !strings.Contains(r.stdout, cliconfig.RepoFileName) {
		t.Errorf("import says %q", r.stdout)
	}

	// The same repository, pointed at the new server.
	path := filepath.Join(from.repoDir, cliconfig.RepoFileName)
	repo, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.Replace(string(repo), from.serverURL, to.serverURL, 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	from.env[cliconfig.EnvToken] = to.token
	after := from.mustRun("", "req", "list", "-o", "json").stdout
	if before != after {
		t.Errorf("requirements differ:\nbefore %s\nafter  %s", before, after)
	}
}
