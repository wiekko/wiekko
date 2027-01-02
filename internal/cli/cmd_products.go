// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"wiekko.net/internal/cli/config"
	"wiekko.net/internal/cli/ops"
	"wiekko.net/internal/cli/output"
	"wiekko.net/internal/cli/render"
	"wiekko.net/internal/client"
)

// The products a repository is configured for (FR-175). The commands in this
// file only edit .wiekko.json; they never change a product on the server.

func productGroup() *command {
	return &command{
		name:    "product",
		summary: "aliases for the products of this repository, for --product, in " + config.RepoFileName + "; export and import a complete product",
		subs: []*command{
			productListCommand(), productAddCommand(), productDefaultCommand(), productRemoveCommand(),
			productExportCommand(), productImportCommand(),
		},
	}
}

// configuredProducts lists the aliases, the default product if it has none,
// and the product in effect if it comes from elsewhere.
func (a *app) configuredProducts() []ops.ConfiguredProduct {
	s := a.settings
	items := []ops.ConfiguredProduct{}
	add := func(alias string, p config.RepoProduct, isDefault bool) {
		items = append(items, ops.ConfiguredProduct{Alias: alias, ID: p.Product, Server: p.Server, Default: isDefault,
			InUse: p.Product == s.Product && config.SameServer(p.Server, s.Server)})
	}
	if r := s.Repo; r != nil {
		if r.Product != "" && !r.DefaultHasAlias() {
			add("", config.RepoProduct{Server: r.Server, Product: r.Product}, true)
		}
		for _, name := range r.Aliases() {
			if _, p, err := r.Lookup(name); err == nil {
				add(name, p, r.IsDefault(p))
			}
		}
	}
	for _, p := range items {
		if p.InUse {
			return items
		}
	}
	if s.Product != "" {
		add("", config.RepoProduct{Server: s.Server, Product: s.Product}, false)
	}
	return items
}

// saveProducts writes the changed file and shows the resulting products.
func (a *app) saveProducts() error {
	if err := config.WriteRepo(a.settings.RepoFile, a.settings.Repo); err != nil {
		return fmt.Errorf("write %s: %w", a.settings.RepoFile, err)
	}
	// `product add --server` names the new product's server, not the one in use.
	a.globals.server = ""
	if err := a.setup(); err != nil { // the change may affect what is in use
		return err
	}
	return a.emitProducts()
}

func (a *app) emitProducts() error {
	items := a.configuredProducts()
	return a.emit(items, func(w io.Writer, f output.Format) error { return render.ConfiguredProducts(w, f, items) })
}

func (a *app) requireRepo() (*config.Repo, error) {
	if a.settings.Repo == nil {
		return nil, usageErr(fmt.Errorf("no %s found: run `wiekko init` first", config.RepoFileName))
	}
	return a.settings.Repo, nil
}

func productListCommand() *command {
	return &command{
		name:    "product list",
		summary: "list the configured products and their aliases",
		run: func(_ context.Context, a *app, args []string) error {
			if err := noArgs("product list", args); err != nil {
				return err
			}
			return a.emitProducts()
		},
	}
}

func productAddCommand() *command {
	return &command{
		name:    "product add",
		args:    "<alias> [product ID]",
		summary: "give a product an alias; --server for one on another server; without an ID, choose from your products",
		run: func(ctx context.Context, a *app, args []string) error {
			if len(args) < 1 || len(args) > 2 {
				return usageErr(errors.New("usage: wiekko product add <alias> [product ID] [--server URL]"))
			}
			alias := args[0]
			if err := config.CheckAlias(alias); err != nil {
				return usageErr(err)
			}
			repo, err := a.requireRepo()
			if err != nil {
				return err
			}
			for _, name := range repo.Aliases() {
				if strings.EqualFold(name, alias) {
					return usageErr(fmt.Errorf("alias %q already exists; remove it first with `wiekko product remove %s`", name, name))
				}
			}

			// The server comes from the flag or the file. WIEKKO_SERVER only
			// applies to one environment and does not belong in the file.
			server := a.globals.server
			if server == "" {
				server = repo.Server
			}
			if server == "" {
				return usageErr(fmt.Errorf("no server in %s: pass --server", config.RepoFileName))
			}
			if server, err = client.NormalizeServer(server); err != nil {
				return usageErr(err)
			}
			id := ""
			if len(args) == 2 {
				if id = args[1]; !config.IsProductID(id) {
					return usageErr(fmt.Errorf("%q is not a product ID", id))
				}
			}
			if id, err = a.checkProduct(ctx, server, id); err != nil {
				return err
			}

			if repo.Product == "" {
				repo.SetDefault(server, id)
			}
			p := config.RepoProduct{Product: id}
			if !config.SameServer(server, repo.Server) {
				p.Server = server
			}
			if repo.Products == nil {
				repo.Products = map[string]config.RepoProduct{}
			}
			repo.Products[alias] = p
			return a.saveProducts()
		},
	}
}

// checkProduct makes sure the product exists on server, or lets the user
// choose one when id is empty. Without a token for that server an ID is taken
// unchecked, with a warning.
func (a *app) checkProduct(ctx context.Context, server, id string) (string, error) {
	token := a.settings.User.Token(server)
	if config.SameServer(server, a.settings.Repo.Server) && config.SameServer(server, a.settings.Server) {
		token = a.settings.Token
	}
	if token == "" && id != "" {
		fmt.Fprintf(a.io.Stderr, "warning: not logged in to %s, so the product ID was not checked; run `wiekko login --server %s`\n", server, server)
		return id, nil
	}
	c, err := a.clientFor(server, token, true)
	if err != nil {
		return "", err
	}
	if id == "" {
		p, err := a.chooseProduct(ctx, c, "give the ID of one")
		if err != nil {
			return "", err
		}
		return p.ID, nil
	}
	if _, err := c.Product(ctx, id); err != nil {
		return "", fmt.Errorf("product %s on %s: %w", id, server, err)
	}
	return id, nil
}

func productDefaultCommand() *command {
	return &command{
		name:    "product default",
		args:    "<alias>",
		summary: "use this product when a command names none",
		run: func(_ context.Context, a *app, args []string) error {
			alias, err := oneArg("product default", "<alias>", args)
			if err != nil {
				return err
			}
			repo, err := a.requireRepo()
			if err != nil {
				return err
			}
			_, p, err := repo.Lookup(alias)
			if err != nil {
				return usageErr(err)
			}
			// The old default would otherwise vanish from the file.
			if repo.Product != "" && !repo.DefaultHasAlias() {
				return usageErr(fmt.Errorf("the current default product has no alias and would be lost; add one first: `wiekko product add <alias> %s`", repo.Product))
			}
			repo.SetDefault(p.Server, p.Product)
			return a.saveProducts()
		},
	}
}

func productRemoveCommand() *command {
	return &command{
		name:    "product remove",
		args:    "<alias>",
		summary: "remove an alias; the product itself and the default stay as they are",
		run: func(_ context.Context, a *app, args []string) error {
			alias, err := oneArg("product remove", "<alias>", args)
			if err != nil {
				return err
			}
			repo, err := a.requireRepo()
			if err != nil {
				return err
			}
			for _, name := range repo.Aliases() {
				if strings.EqualFold(name, alias) {
					delete(repo.Products, name)
					return a.saveProducts()
				}
			}
			_, _, err = repo.Lookup(alias) // names the known aliases
			return usageErr(err)
		},
	}
}
