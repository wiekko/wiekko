// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package config

import (
	"path/filepath"
	"strings"
	"testing"
)

const (
	idServer = "11111111-1111-4111-8111-111111111111"
	idClient = "22222222-2222-4222-8222-222222222222"
	idOther  = "33333333-3333-4333-8333-333333333333"
)

func TestResolveAlias(t *testing.T) {
	cfgDir, repoDir := t.TempDir(), t.TempDir()
	writeFile(t, filepath.Join(repoDir, RepoFileName), `{"server":"https://a.example","product":"`+idServer+`","products":{
		"server":{"product":"`+idServer+`"},
		"client":{"product":"`+idClient+`"},
		"other":{"server":"https://b.example","product":"`+idOther+`"}}}`)
	u := &User{}
	_ = u.SetToken("https://a.example", "tok-a", "")
	_ = u.SetToken("https://b.example", "tok-b", "")
	if err := SaveUser(filepath.Join(cfgDir, "config.json"), u); err != nil {
		t.Fatal(err)
	}

	for _, c := range []struct {
		name                   string
		env                    map[string]string
		flags                  Overrides
		server, product, token string
		withheld               bool
		err                    string
	}{
		{name: "default", server: "https://a.example", product: idServer, token: "tok-a"},
		{name: "alias", flags: Overrides{Product: "Client"}, server: "https://a.example", product: idClient, token: "tok-a"},
		{name: "alias from environment", env: map[string]string{EnvProduct: "client"}, server: "https://a.example", product: idClient, token: "tok-a"},
		{name: "flag beats environment", env: map[string]string{EnvProduct: "nope"}, flags: Overrides{Product: "client"}, server: "https://a.example", product: idClient, token: "tok-a"},
		{name: "ID", flags: Overrides{Product: idOther}, server: "https://a.example", product: idOther, token: "tok-a"},
		{name: "alias on another server", flags: Overrides{Product: "other"}, server: "https://b.example", product: idOther, token: "tok-b"},
		{name: "environment token stays with the default server", env: map[string]string{EnvToken: "env-tok"}, flags: Overrides{Product: "other"},
			server: "https://b.example", product: idOther, token: "tok-b", withheld: true},
		{name: "environment token with an alias on the default server", env: map[string]string{EnvToken: "env-tok"}, flags: Overrides{Product: "client"},
			server: "https://a.example", product: idClient, token: "env-tok"},
		{name: "explicit server matches the alias", env: map[string]string{EnvToken: "env-tok", EnvServer: "https://B.example/"}, flags: Overrides{Product: "other"},
			server: "https://B.example/", product: idOther, token: "env-tok"},
		{name: "explicit server contradicts the alias", env: map[string]string{EnvToken: "env-tok", EnvServer: "https://a.example"}, flags: Overrides{Product: "other"},
			server: "https://a.example", token: "env-tok", err: "https://b.example"},
		{name: "unknown", flags: Overrides{Product: "nope"}, server: "https://a.example", token: "tok-a", err: "client, other, server"},
	} {
		t.Run(c.name, func(t *testing.T) {
			env := map[string]string{EnvConfigDir: cfgDir}
			for k, v := range c.env {
				env[k] = v
			}
			s, err := Resolve(repoDir, envFunc(env), c.flags)
			if err != nil {
				t.Fatal(err)
			}
			if s.Server != c.server || s.Product != c.product || s.Token != c.token || s.EnvTokenWithheld != c.withheld {
				t.Errorf("settings = %+v", s)
			}
			if (c.err == "") != (s.ProductErr == nil) || (c.err != "" && !strings.Contains(s.ProductErr.Error(), c.err)) {
				t.Errorf("ProductErr = %v, want %q", s.ProductErr, c.err)
			}
		})
	}
}

// Changing the default must not change what any alias points at.
func TestSetDefaultKeepsAliases(t *testing.T) {
	r := &Repo{Server: "https://a.example", Product: idServer, Products: map[string]RepoProduct{
		"server": {Product: idServer},
		"client": {Product: idClient},
		"other":  {Server: "https://b.example", Product: idOther},
	}}
	before := map[string]RepoProduct{}
	for _, n := range r.Aliases() {
		_, before[n], _ = r.Lookup(n)
	}
	for _, next := range []string{"other", "client", "server"} {
		_, p, err := r.Lookup(next)
		if err != nil {
			t.Fatal(err)
		}
		r.SetDefault(p.Server, p.Product)
		if !r.IsDefault(p) {
			t.Errorf("%s is not the default: %+v", next, r)
		}
		for n, want := range before {
			if _, got, _ := r.Lookup(n); got != want {
				t.Errorf("default %s: %s = %+v, want %+v", next, n, got, want)
			}
		}
	}
	if r.Products["client"].Server != "" {
		t.Errorf("redundant server kept: %+v", r.Products)
	}
}

func TestCheckAlias(t *testing.T) {
	for _, ok := range []string{"client", "web-ui", "v2.server", "A_1"} {
		if err := CheckAlias(ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "-x", "a b", "a:b", idServer} {
		if CheckAlias(bad) == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}
