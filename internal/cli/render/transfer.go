// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package render

import (
	"fmt"
	"io"
	"strings"

	"wiekko.net/internal/cli/ops"
)

// moved says that an item was found in another product than asked (FR-180).
func moved(d *doc, m *ops.MovedFrom) {
	if m == nil {
		return
	}
	product := m.ProductID
	if m.Product != "" {
		product = m.Product + " (" + m.ProductID + ")"
	}
	d.kv("Moved", "was "+m.Ref+" here, now in the product "+product)
}

// Transfer renders what a transfer did, or would do.
func Transfer(w io.Writer, v *ops.TransferView) error {
	var d doc
	title := "Transferred to "
	if v.DryRun {
		title = "Transfer to "
	}
	d.h(1, title+v.TargetProduct)
	if v.DryRun {
		d.text("Dry run: nothing was changed.")
	}
	if len(v.Items) > 0 {
		rows := make([][]string, 0, len(v.Items))
		for _, it := range v.Items {
			identifier := it.NewIdentifier
			if identifier == "" {
				identifier = "?"
			}
			note := ""
			if it.MovesWithParent {
				note = "moves with its parent"
			}
			rows = append(rows, []string{it.OldIdentifier, identifier, it.Kind, it.Title, it.CategoryTo, it.StatusTo, note})
		}
		d.table([]string{"Old", "New", "Kind", "Title", "Category", "Status", "Note"}, rows)
	}
	var lost []string
	for _, it := range v.Items {
		for _, c := range it.Cleared {
			lost = append(lost, fmt.Sprintf("%s: %s %s", it.OldIdentifier, c.Field, c.Value))
		}
		for _, l := range it.RemovedLinks {
			lost = append(lost, fmt.Sprintf("%s: link to %s %s", it.OldIdentifier, strings.ReplaceAll(l.Type, "_", " "), l.Label))
		}
	}
	if len(lost) > 0 {
		d.h(2, "Not kept")
		d.list(lost)
	}
	if len(v.MissingCategories) > 0 {
		d.h(2, "Categories to choose")
		var lines []string
		for _, m := range v.MissingCategories {
			var known []string
			for _, c := range v.TargetCategories {
				if c.EntityType == m.EntityType {
					known = append(known, c.Prefix+" ("+c.Name+")")
				}
			}
			lines = append(lines, fmt.Sprintf("%s (%s) has no counterpart; choose one of %s, e.g. %s=…",
				m.Prefix, m.Name, strings.Join(known, ", "), m.Prefix))
		}
		d.list(lines)
	}
	if len(v.Refused) > 0 {
		d.h(2, "Cannot be transferred")
		lines := make([]string, 0, len(v.Refused))
		for _, r := range v.Refused {
			lines = append(lines, r.Item+": "+r.Reason)
		}
		d.list(lines)
	}
	return d.write(w)
}
