// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package product

import (
	"strings"
	"testing"

	"github.com/a-h/templ"

	"wiekko.net/internal/model"
	"wiekko.net/web/templates"
	"wiekko.net/web/templates/patterns"
)

// UR-174: a board scrolls inside its own box, under column headers that
// stick to its top, while the page keeps breadcrumb and header in view. As
// with the tables (UR-164), every level from the page root down to the
// scroll box has to take part, or the board grows with its cards and the
// page scrolls again.

func boardScrollSurface(split bool) templates.BoardSurfaceProps {
	col := templates.BoardColumn{Name: "Open", Cards: []templates.BoardCard{{EntityType: "requirement", ID: "r1", Identifier: "FR-1", Title: "One"}}}
	s := templates.BoardSurfaceProps{ProductID: "p1", Split: split}
	if split {
		s.ReqColumns = []templates.BoardColumn{col}
		s.DefColumns = []templates.BoardColumn{col}
	} else {
		s.Columns = []templates.BoardColumn{col}
	}
	return s
}

func assertScrollingBoard(t *testing.T, name, html string, boards int) {
	t.Helper()
	if !strings.Contains(html, `class="`+patterns.BoardSurfaceClass+`"`) {
		t.Errorf("%s: the board surface does not take the page's remaining height", name)
	}
	if got := strings.Count(html, `<div data-board class="overflow-auto `); got != boards {
		t.Errorf("%s: %d boards scroll in their own box, want %d", name, got, boards)
	}
	if !strings.Contains(html, `class="sticky top-0 z-10 flex items-center justify-between`) {
		t.Errorf("%s: the column headers do not stick", name)
	}
	if !strings.Contains(html, `class="flex min-h-full gap-4`) {
		t.Errorf("%s: the columns do not reach the bottom of the scroll box", name)
	}
}

func TestBoardsScrollUnderStickyColumnHeaders(t *testing.T) {
	product := &model.Product{ID: "p1", Name: "Product"}
	sprint := &model.Sprint{ID: "s1", Name: "Sprint 1"}
	pages := []struct {
		name   string
		page   templ.Component
		boards int
	}{
		{"board", BoardPage(BoardPageProps{Product: product, Surface: boardScrollSurface(false)}), 1},
		{"split board", BoardPage(BoardPageProps{Product: product, Surface: boardScrollSurface(true)}), 2},
		{"defects board", DefectsBoardPage(DefectsBoardPageProps{Product: product, Surface: boardScrollSurface(false)}), 1},
		{"sprint board", SprintDetailPage(SprintDetailProps{Product: product, Sprint: sprint, Board: boardScrollSurface(false)}), 1},
	}
	for _, p := range pages {
		html := renderTable(t, p.page)
		root := patterns.TableViewPageClass
		if p.name == "sprint board" {
			root = patterns.BoardTabsPageClass
		}
		if !strings.Contains(html, `class="`+root+`"`) {
			t.Errorf("%s: the page root does not fill the main area", p.name)
		}
		assertScrollingBoard(t, p.name, html, p.boards)
	}

	// The split view's panels and the sprint's board tab are sized without
	// setting display, so switching tabs can still hide them.
	split := renderTable(t, BoardPage(BoardPageProps{Product: product, Surface: boardScrollSurface(true)}))
	if !strings.Contains(split, `data-board-panel="def" class="hidden tall:min-h-72 tall:flex-1"`) {
		t.Error("split board: the hidden panel is not sized like the visible one")
	}
	sprintHTML := renderTable(t, SprintDetailPage(SprintDetailProps{Product: product, Sprint: sprint, Board: boardScrollSurface(false)}))
	if !strings.Contains(sprintHTML, `class="tab-panel py-4 `+patterns.BoardPanelClass+`"`) {
		t.Error("sprint board: the board tab panel does not take the page's remaining height")
	}
	if strings.Contains(patterns.BoardPanelClass+" ", "flex ") {
		t.Errorf("BoardPanelClass %q sets display, which would override the tab's hidden", patterns.BoardPanelClass)
	}
	// In an accordion the sprint board scrolls with the page (UR-163): its
	// height is bounded only where the tab bar shows.
	if !strings.Contains(sprintHTML, `class="@container/tabs `+patterns.BoardTabsClass+`"`) {
		t.Error("sprint board: the tabs do not take the page's remaining height")
	}
	for _, c := range strings.Fields(patterns.BoardTabsPageClass + " " + patterns.BoardTabsClass + " " + patterns.BoardPanelClass) {
		if strings.Contains(c, "tall:") && !strings.HasPrefix(c, "tabs:") {
			t.Errorf("sprint board: %q also bounds the board in an accordion", c)
		}
	}
}
