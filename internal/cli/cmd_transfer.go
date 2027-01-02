// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"wiekko.net/internal/cli/config"
	"wiekko.net/internal/cli/ops"
	"wiekko.net/internal/cli/output"
	"wiekko.net/internal/cli/render"
)

// transferTarget turns a product alias or ID into the ID of a product on the
// server in use; products cannot be reached across servers (FR-180).
func (a *app) transferTarget(to string) (string, error) {
	if repo := a.settings.Repo; repo != nil {
		_, p, err := repo.Lookup(to)
		if err == nil {
			if !config.SameServer(p.Server, a.settings.Server) {
				return "", fmt.Errorf("product %q is on another server; items can only be transferred within one", to)
			}
			return p.Product, nil
		}
		if !config.IsProductID(to) {
			return "", err
		}
	}
	if !config.IsProductID(to) {
		return "", fmt.Errorf("%q is neither a product alias in %s nor a product ID", to, config.RepoFileName)
	}
	return to, nil
}

func transferCommand() *command {
	var in ops.Transfer
	return &command{
		name:    "transfer",
		args:    "<DF-17|FR-12|ID>...",
		summary: "move defects, tasks and requirements, with all items below them, to another product of the server (owner role)",
		flags: func(fs *flag.FlagSet) {
			fs.StringVar(&in.To, "to", "", "the product to move them to: an alias or a product ID (required)")
			fs.Var((*repeatedFlag)(&in.Categories), "category", "category in the target product for items whose own has no counterpart, e.g. SR, or FR=SR for those of category FR only; repeat for several")
			fs.BoolVar(&in.DryRun, "dry-run", false, "show the new identifiers and what the items lose, without changing anything")
		},
		run: func(ctx context.Context, a *app, args []string) error {
			if len(args) == 0 || strings.TrimSpace(in.To) == "" {
				return usageErr(errors.New("usage: wiekko transfer <item>... --to <product> [--category …] [--dry-run]"))
			}
			s, err := a.session()
			if err != nil {
				return err
			}
			in.Items = args
			v, err := s.TransferItems(ctx, in)
			if err != nil {
				return usageIfInput(err)
			}
			return a.emit(v, func(w io.Writer, _ output.Format) error { return render.Transfer(w, v) })
		},
	}
}
