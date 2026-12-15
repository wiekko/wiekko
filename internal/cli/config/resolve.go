// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package config

import (
	"fmt"
	"strings"
)

// Overrides are the values given on the command line; empty means "not set".
type Overrides struct {
	Server    string
	Product   string
	Output    string
	AllowHTTP bool
}

// Settings is the resolved configuration for one CLI invocation. The *Source
// fields name where a value came from, for `wiekko whoami` and error messages.
type Settings struct {
	Server        string
	ServerSource  string
	Product       string
	ProductSource string
	Token         string
	TokenSource   string
	Output        string
	AllowHTTP     bool

	// ProductErr says why the product asked for cannot be used: an unknown
	// alias, or one on another server than the one set explicitly. Product is
	// empty then. It is not returned by Resolve so that commands that need no
	// product, e.g. those that repair the aliases, still run.
	ProductErr error
	// EnvTokenWithheld is set when WIEKKO_TOKEN is not used because an alias
	// led to another server than the default one.
	EnvTokenWithheld bool

	RepoFile string // path of the .wiekko.json in effect; "" if none
	Repo     *Repo  // its content; nil if none
	UserFile string // path of the user config file (may not exist yet)
	User     *User  // loaded user config, for commands that modify it
}

// Resolve merges user config, repo config, environment and flags. Precedence,
// lowest to highest: user config → repo config → environment → flags. The
// token is looked up for the server that wins, so switching servers via flag
// or environment also switches credentials.
func Resolve(cwd string, getenv func(string) string, o Overrides) (*Settings, error) {
	s := &Settings{}

	userFile, err := UserFile(getenv)
	if err != nil {
		return nil, err
	}
	s.UserFile = userFile
	if s.User, err = LoadUser(userFile); err != nil {
		return nil, err
	}

	repoFile, repo, err := FindRepo(cwd)
	if err != nil {
		return nil, err
	}
	s.RepoFile, s.Repo = repoFile, repo

	set := func(dst, src *string, value, source string) {
		if value != "" {
			*dst, *src = value, source
		}
	}

	var outputSource string
	set(&s.Output, &outputSource, s.User.Output, "user config")
	if repo != nil {
		set(&s.Server, &s.ServerSource, repo.Server, repoFile)
		set(&s.Product, &s.ProductSource, repo.Product, repoFile)
	}
	set(&s.Server, &s.ServerSource, getenv(EnvServer), EnvServer)
	set(&s.Product, &s.ProductSource, getenv(EnvProduct), EnvProduct)
	set(&s.Output, &outputSource, getenv(EnvOutput), EnvOutput)
	set(&s.Server, &s.ServerSource, o.Server, "--server")
	set(&s.Product, &s.ProductSource, o.Product, "--product")
	set(&s.Output, &outputSource, o.Output, "--output")
	s.resolveAlias()

	s.AllowHTTP = o.AllowHTTP || Truthy(getenv(EnvAllowHTTP))

	envToken := getenv(EnvToken)
	if s.EnvTokenWithheld = s.EnvTokenWithheld && envToken != ""; s.EnvTokenWithheld {
		envToken = ""
	}
	if t := envToken; t != "" {
		s.Token, s.TokenSource = t, EnvToken
	} else if s.Server != "" {
		if t := s.User.Token(s.Server); t != "" {
			s.Token, s.TokenSource = t, userFile
		}
	}
	return s, nil
}

// resolveAlias replaces an alias given by flag or environment with its
// product and, unless a server was set explicitly, its server. Without
// aliases in the repository every value is taken as an ID.
func (s *Settings) resolveAlias() {
	if s.Repo == nil || len(s.Repo.Products) == 0 || s.Product == "" ||
		s.ProductSource == s.RepoFile || IsProductID(s.Product) {
		return
	}
	name, p, err := s.Repo.Lookup(s.Product)
	if err != nil {
		s.Product, s.ProductErr = "", err
		return
	}
	s.Product, s.ProductSource = p.Product, fmt.Sprintf("%s, alias %s", s.ProductSource, name)
	if s.Repo.Products[name].Server == "" {
		return // follows whatever server is in effect, like the default product
	}
	if s.Server != "" && s.ServerSource != s.RepoFile {
		// An explicit server pins where the token goes (see
		// docs/cli/ci-integration.md); the file must not override it.
		if !SameServer(p.Server, s.Server) {
			s.Product = ""
			s.ProductErr = fmt.Errorf("product %q is on %s, but %s sets the server to %s", name, p.Server, s.ServerSource, s.Server)
		}
		return
	}
	// WIEKKO_TOKEN belongs to the default server; it never follows an alias
	// to another one.
	s.EnvTokenWithheld = !SameServer(p.Server, s.Repo.Server)
	s.Server, s.ServerSource = p.Server, s.RepoFile
}

// Truthy reports whether an environment variable value means "on" (1, true,
// yes, on; case-insensitive).
func Truthy(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}
