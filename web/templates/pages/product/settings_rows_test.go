// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package product

import (
	"strings"
	"testing"

	"github.com/a-h/templ"

	"wiekko.net/internal/model"
)

// UC-60: on a phone, settings rows with several controls put the name on a
// line of its own. On a single line the card would clip the controls at the
// end, such as Delete and Add.
func TestSettingsRowsWrapOnNarrowPages(t *testing.T) {
	lists := []struct {
		name string
		list templ.Component
		rows int // list rows and add forms with several controls
	}{
		{"categories", CategoryListFragment("p1", "requirement", []*model.Category{{ID: "c1", Name: "Functionality", Prefix: "FR"}}, nil), 2},
		{"synced statuses", SyncedStatusListFragment("p1", []*model.Status{{ID: "s1", Name: "New"}}), 2},
		{"statuses", StatusListFragment("p1", "defect", []*model.Status{{ID: "s1", Name: "New"}}), 2},
		{"pyramid levels", PyramidListFragment("p1", []*model.PyramidLevel{{ID: "l1", Name: "Unit"}}), 1},
	}
	for _, l := range lists {
		html := renderTable(t, l.list)
		if got := strings.Count(html, `class="`+settingsRowClass); got != l.rows {
			t.Errorf("%s: %d rows wrap, want %d", l.name, got, l.rows)
		}
		if got := strings.Count(html, "accordion:basis-full"); got != l.rows {
			t.Errorf("%s: %d names take a line of their own, want %d", l.name, got, l.rows)
		}
	}
}
