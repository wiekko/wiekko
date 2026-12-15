// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package ui

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/a-h/templ"

	"wiekko.net/web/templates"
)

// TestTabsRenderBarAndAccordion covers UR-163: the same panels serve a tab
// bar and, where the content is narrow, an accordion with one header above
// each panel.
func TestTabsRenderBarAndAccordion(t *testing.T) {
	tabs := templates.WithCounts([]templates.TabDef{
		{ID: "overview", Label: "Overview", HxGet: "/x/overview", Active: true},
		{ID: "links", Label: "Links", HxGet: "/x/links"},
		{ID: "history", Label: "History", HxGet: "/x/history"},
	}, map[string]int{"links": 3})
	var sb strings.Builder
	ctx := templ.WithChildren(context.Background(), templ.Raw("<p>overview content</p>"))
	if err := Tabs(TabsProps{Tabs: tabs}).Render(ctx, &sb); err != nil {
		t.Fatal(err)
	}
	html := sb.String()

	// Each header comes right before its own panel, in tab order.
	var order []string
	for _, m := range regexp.MustCompile(`data-accordion-id="[a-z]+"|<div id="tab-panel-[a-z]+"`).FindAllString(html, -1) {
		order = append(order, strings.TrimSuffix(m[strings.Index(m, `="`)+2:], `"`))
	}
	want := []string{"overview", "tab-panel-overview", "links", "tab-panel-links", "history", "tab-panel-history"}
	if !slices.Equal(order, want) {
		t.Errorf("headers and panels = %v, want %v", order, want)
	}

	if n := strings.Count(html, `hx-get="/x/links"`); n != 1 {
		t.Errorf("%d elements load the links tab, want only the tab itself", n)
	}
	// Both labels carry the count, so the script can keep both current.
	if n := strings.Count(html, `data-tab-badge="links"`); n != 2 {
		t.Errorf("%d count badges for links, want 2", n)
	}
	if strings.Contains(html, `data-tab-badge="history"`) {
		t.Error("history has no count but shows a badge")
	}
	for _, s := range []string{
		`data-accordion-id="overview" onclick="toggleAccordion(this)" aria-expanded="true" aria-controls="tab-panel-overview"`,
		`data-accordion-id="links" onclick="toggleAccordion(this)" aria-expanded="false" aria-controls="tab-panel-links"`,
		`<div id="tab-panel-overview" class="tab-panel py-4 "><p>overview content</p></div>`,
		`<div id="tab-panel-links" class="tab-panel hidden py-4">`,
	} {
		if !strings.Contains(html, s) {
			t.Errorf("missing %s", s)
		}
	}
}
