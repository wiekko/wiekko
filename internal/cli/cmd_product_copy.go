// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"wiekko.net/internal/cli/config"
	"wiekko.net/internal/cli/output"
	"wiekko.net/internal/client"
)

// Moving a complete product to another server (FR-179). The servers write and
// read the file; the CLI only carries it.

// exportedProduct is the outcome of `product export`.
type exportedProduct struct {
	ProductID string `json:"product_id"`
	Product   string `json:"product"`
	Server    string `json:"server"`
	File      string `json:"file"`
	Bytes     int64  `json:"bytes"`
}

// exportFileName suggests a name for a product's file.
func exportFileName(product string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(product) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case b.Len() > 0 && !strings.HasSuffix(b.String(), "-"):
			b.WriteByte('-')
		}
	}
	name := strings.Trim(b.String(), "-")
	if name == "" {
		name = "product"
	}
	return name + ".wiekko.zip"
}

func productExportCommand() *command {
	return &command{
		name:    "product export",
		args:    "[file]",
		summary: "save the complete product in a file, to import it on another server (owner role); the product stays as it is",
		run: func(ctx context.Context, a *app, args []string) error {
			if len(args) > 1 {
				return usageErr(errors.New("usage: wiekko product export [file]"))
			}
			s, err := a.session()
			if err != nil {
				return err
			}
			p, err := s.Product(ctx)
			if err != nil {
				return err
			}
			name := exportFileName(p.Name)
			if len(args) == 1 {
				name = args[0]
			}
			if _, err := os.Lstat(name); err == nil {
				return usageErr(fmt.Errorf("%s already exists", name))
			}
			n, err := saveExport(ctx, s.C, p.ID, name)
			if err != nil {
				return err
			}
			v := exportedProduct{ProductID: p.ID, Product: p.Name, Server: s.C.Server(), File: name, Bytes: n}
			return a.emit(v, func(w io.Writer, _ output.Format) error {
				_, err := fmt.Fprintf(w, "Saved %s in %s (%s).\n\n"+
					"The file holds everything in the product, including attachments and usernames, and is not encrypted: keep it safe and delete it when you are done.\n"+
					"Import it with an administrator's token: wiekko product import %s --server <new server>\n"+
					"Changes made here from now on are not in the file.\n", p.Name, name, humanSize(n), name)
				return err
			})
		},
	}
}

// saveExport downloads the product next to its final place, so that a file
// under that name is always complete. Only the user can read it.
func saveExport(ctx context.Context, c *client.Client, productID, name string) (n int64, err error) {
	part, err := os.CreateTemp(filepath.Dir(name), ".wiekko-export-*") // mode 0600
	if err != nil {
		return 0, err
	}
	defer func() {
		if err != nil {
			_ = part.Close()
			_ = os.Remove(part.Name())
		}
	}()
	if n, err = c.ExportProduct(ctx, productID, part); err != nil {
		return 0, err
	}
	if err = part.Close(); err != nil {
		return 0, err
	}
	return n, os.Rename(part.Name(), name)
}

func humanSize(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GiB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	}
	return fmt.Sprintf("%d KiB", (n+1023)/1024)
}

func productImportCommand() *command {
	var users []string
	return &command{
		name:    "product import",
		args:    "<file>",
		summary: "add a product exported from another server of the same version, with --server for the new one (administrators only)",
		flags: func(fs *flag.FlagSet) {
			fs.Var((*repeatedFlag)(&users), "user", "use another user of this server for one in the file, as old=new; repeat for several")
		},
		run: func(ctx context.Context, a *app, args []string) error {
			name, err := oneArg("product import", "<file>", args)
			if err != nil {
				return err
			}
			mapping := map[string]string{}
			for _, u := range users {
				from, to, ok := strings.Cut(u, "=")
				if from, to = strings.TrimSpace(from), strings.TrimSpace(to); !ok || from == "" || to == "" {
					return usageErr(fmt.Errorf("--user %q must have the form old=new", u))
				}
				mapping[from] = to
			}
			file, err := os.Open(name)
			if err != nil {
				return usageErr(err)
			}
			defer func() { _ = file.Close() }()
			c, err := a.newClient(true)
			if err != nil {
				return err
			}
			res, err := c.ImportProduct(ctx, file, mapping)
			if err != nil {
				var ae *client.APIError
				if errors.As(err, &ae) && ae.Code == "UNKNOWN_USERS" {
					return fmt.Errorf("%w\nMap each with --user <name in the file>=<user on this server>. Nothing was imported.", err)
				}
				return err
			}
			return a.emit(res, func(w io.Writer, _ output.Format) error {
				fmt.Fprintf(w, "Imported %s (%s) to %s: %d requirements and tasks, %d defects, %d test cases, %d comments, %d attachments.\n",
					res.Product.Name, res.Product.ID, c.Server(), res.Rows["requirements"], res.Rows["defects"], res.Rows["test_cases"], res.Rows["comments"], res.Rows["attachments"])
				if len(res.LostDefects) > 0 {
					fmt.Fprint(w, "\nThese defects had been transferred to another product and are not on this server. The results keep their verdict, and a comment on the test case names the defect:\n")
					for _, l := range res.LostDefects {
						fmt.Fprintf(w, "- %s: %s, in %s\n", l.Identifier, l.TestTitle, l.Campaign)
					}
				}
				_, err := fmt.Fprintf(w, "\nTo use it in a repository, change \"server\" in %s. The product is still on the old server; its owner can delete it there.\n", config.RepoFileName)
				return err
			})
		},
	}
}
