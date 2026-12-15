// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package config

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"wiekko.net/internal/client"
)

// Product aliases (FR-175): .wiekko.json can name several products, so that
// `--product client` works in a repository holding more than one. The file's
// top-level server and product stay the default, which is all an older CLI
// reads.

// RepoProduct is a product with an alias in .wiekko.json.
type RepoProduct struct {
	// Server is set when the product is on another server than the default
	// product.
	Server  string `json:"server,omitempty"`
	Product string `json:"product"`
}

var (
	aliasPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
	idPattern    = regexp.MustCompile(`^[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$`)
)

// IsProductID reports whether v has the form of a product ID (a UUID).
func IsProductID(v string) bool { return idPattern.MatchString(v) }

// CheckAlias validates a new alias.
func CheckAlias(alias string) error {
	if !aliasPattern.MatchString(alias) || IsProductID(alias) {
		return fmt.Errorf("invalid alias %q: use letters, digits, '.', '_' and '-', starting with a letter or digit", alias)
	}
	return nil
}

// SameServer reports whether two server URLs name the same server.
func SameServer(a, b string) bool {
	na, errA := client.NormalizeServer(a)
	nb, errB := client.NormalizeServer(b)
	if errA != nil || errB != nil {
		return a == b
	}
	return na == nb
}

// Aliases returns the aliases in alphabetical order.
func (r *Repo) Aliases() []string {
	names := make([]string, 0, len(r.Products))
	for name := range r.Products {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// Lookup finds an alias, ignoring case, and returns it as written in the file
// with its product. The product's server is filled in.
func (r *Repo) Lookup(alias string) (string, RepoProduct, error) {
	for _, name := range r.Aliases() {
		if strings.EqualFold(name, alias) {
			p := r.Products[name]
			if p.Product == "" {
				return "", RepoProduct{}, fmt.Errorf("%s: alias %q has no product ID", RepoFileName, name)
			}
			if p.Server == "" {
				p.Server = r.Server
			}
			return name, p, nil
		}
	}
	known := "none"
	if len(r.Products) > 0 {
		known = strings.Join(r.Aliases(), ", ")
	}
	return "", RepoProduct{}, fmt.Errorf("unknown product %q (products in %s: %s)", alias, RepoFileName, known)
}

// IsDefault reports whether p, as returned by Lookup, is the default product.
func (r *Repo) IsDefault(p RepoProduct) bool {
	return p.Product == r.Product && SameServer(p.Server, r.Server)
}

// DefaultHasAlias reports whether the default product has an alias.
func (r *Repo) DefaultHasAlias() bool {
	for _, name := range r.Aliases() {
		if _, p, err := r.Lookup(name); err == nil && r.IsDefault(p) {
			return true
		}
	}
	return false
}

// SetDefault makes a product the default. Aliases without a server of their
// own follow the top-level one, so when that changes they get the old server
// spelled out and keep pointing at the same product.
func (r *Repo) SetDefault(server, product string) {
	old := r.Server
	r.Server, r.Product = server, product
	for name, p := range r.Products {
		if p.Server == "" {
			p.Server = old
		}
		if SameServer(p.Server, server) {
			p.Server = ""
		}
		r.Products[name] = p
	}
}
