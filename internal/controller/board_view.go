// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package controller

import (
	"cmp"
	"slices"
	"time"

	"wiekko.net/internal/model"
	"wiekko.net/web/templates"
)

// This file holds the projection from domain entities onto board columns and
// cards. Three surfaces share it: the product board, the defects board and the
// sprint detail's board tab.

// buildBoardSurface projects requirements, tasks and defects onto columns,
// honouring the product's StatusSync setting (one merged board vs two tabbed
// ones). Pass nil for either entity slice to leave that type off the board.
// canMove says whether the viewer may move cards at all, moveInactive whether
// that includes items not activated for work (owners only, FR-116).
func buildBoardSurface(
	productID string,
	p *model.Product,
	canMove, moveInactive bool,
	reqStatuses, defStatuses []*model.Status,
	items []*model.Requirement,
	defects []*model.Defect,
	prefixes map[string]string,
	groupPrefix string,
) templates.BoardSurfaceProps {
	props := templates.BoardSurfaceProps{
		ProductID:   productID,
		CanMove:     canMove,
		GroupPrefix: groupPrefix,
	}

	reqCards, strandedReq, strandedTask := buildBacklogCards(productID, items, prefixes, moveInactive)
	defCards, strandedDef := buildDefectCards(productID, defects, moveInactive)
	props.StrandedReq = strandedReq
	props.StrandedTask = strandedTask
	props.StrandedDef = strandedDef

	if p.StatusSync {
		props.Split = false
		props.Columns = mergedBoardColumns(reqStatuses, defStatuses, reqCards, defCards)
	} else {
		props.Split = true
		props.ReqColumns = entityBoardColumns(reqStatuses, reqCards, true)
		props.DefColumns = entityBoardColumns(defStatuses, defCards, false)
	}
	if p.WorkflowMode == model.WorkflowModeKanban {
		showActiveColumns(props.Columns, props.ReqColumns, props.DefColumns)
	}
	return props
}

// showActiveColumns turns on the active-column marker, which only means
// something on a kanban board.
func showActiveColumns(sets ...[]templates.BoardColumn) {
	for _, cols := range sets {
		for i := range cols {
			cols[i].ShowActive = true
		}
	}
}

// canMoveInactive reports whether the viewer may move items that are not
// activated for work, which is what activates them on a kanban board.
func canMoveInactive(user *model.User, role string) bool {
	return user.IsAdmin || role == model.RoleOwner
}

func canMoveCards(user *model.User, role string) bool {
	if user.IsAdmin {
		return true
	}
	return role == model.RoleDeveloper || role == model.RoleOwner
}

// buildBacklogCards turns requirements and tasks into board cards. Both kinds
// carry requirement status IDs, so they land in one map and share the columns;
// the card's EntityType is what tells them apart on screen.
func buildBacklogCards(productID string, items []*model.Requirement, prefixes map[string]string, moveInactive bool) (byStatus map[string][]templates.BoardCard, strandedReq, strandedTask []templates.BoardCard) {
	byStatus = make(map[string][]templates.BoardCard)
	for _, item := range items {
		card := backlogCard(productID, item, prefixes)
		card.Locked = !moveInactive && !item.IsActive
		if item.StatusID == "" {
			if item.Kind == model.RequirementKindTask {
				strandedTask = append(strandedTask, card)
			} else {
				strandedReq = append(strandedReq, card)
			}
			continue
		}
		byStatus[item.StatusID] = append(byStatus[item.StatusID], card)
	}
	return byStatus, strandedReq, strandedTask
}

// backlogCard builds a single requirement/task card whose MoveURL points at the
// product-level status endpoint. A status change is the same operation whichever
// board triggered it, so every board reuses those handlers.
func backlogCard(productID string, item *model.Requirement, prefixes map[string]string) templates.BoardCard {
	segment := "requirements"
	if item.Kind == model.RequirementKindTask {
		segment = "tasks"
	}
	return templates.BoardCard{
		EntityType:     item.Kind,
		ID:             item.ID,
		Identifier:     model.EntityIdentifier(categoryPrefix(prefixes, item.CategoryID), item.SequenceNumber),
		Title:          item.Title,
		Priority:       item.Priority,
		CreatedAt:      cardCreatedAt(item.CreatedAt),
		SequenceNumber: item.SequenceNumber,
		MoveURL:        "/products/" + productID + "/board/" + segment + "/" + item.ID + "/status",
	}
}

func buildDefectCards(productID string, defects []*model.Defect, moveInactive bool) (byStatus map[string][]templates.BoardCard, stranded []templates.BoardCard) {
	byStatus = make(map[string][]templates.BoardCard)
	for _, d := range defects {
		card := defectCard(productID, d)
		card.Locked = !moveInactive && !d.IsActive
		if d.StatusID == "" {
			stranded = append(stranded, card)
			continue
		}
		byStatus[d.StatusID] = append(byStatus[d.StatusID], card)
	}
	return byStatus, stranded
}

func defectCard(productID string, d *model.Defect) templates.BoardCard {
	return templates.BoardCard{
		EntityType:     "defect",
		ID:             d.ID,
		Identifier:     d.Identifier,
		Title:          d.Title,
		Priority:       d.Priority,
		CreatedAt:      cardCreatedAt(d.CreatedAt),
		SequenceNumber: d.SequenceNumber,
		MoveURL:        "/products/" + productID + "/board/defects/" + d.ID + "/status",
	}
}

// cardCreatedAt parses an entity's creation time. PostgreSQL returns it with
// the local offset, which changes with daylight saving time, so the strings
// themselves do not sort.
func cardCreatedAt(s string) time.Time {
	t, _ := time.Parse(time.RFC3339, s)
	return t
}

// sortCards puts cards of different entity types in one common order, the one
// the store lists each type in (store.itemOrder): priority with 1 first and
// items without one last, then the oldest, then the number, then the ID
// (DF-13).
func sortCards(cards []templates.BoardCard) {
	slices.SortFunc(cards, func(a, b templates.BoardCard) int {
		return cmp.Or(
			comparePriority(a.Priority, b.Priority),
			a.CreatedAt.Compare(b.CreatedAt),
			cmp.Compare(a.SequenceNumber, b.SequenceNumber),
			cmp.Compare(a.ID, b.ID),
		)
	})
}

// comparePriority orders priorities with the lowest number first; 0 and below
// mean no priority and come last, all equal (DF-2).
func comparePriority(a, b int) int {
	switch {
	case a > 0 && b > 0:
		return cmp.Compare(a, b)
	case a > 0:
		return -1
	case b > 0:
		return 1
	}
	return 0
}

// mergedBoardColumns pairs requirement and defect statuses by position and
// returns a single column set covering both entity types, the cards of each
// column in one common order. Used when
// Product.StatusSync is true (parallel sets guaranteed by the service layer).
func mergedBoardColumns(reqStatuses, defStatuses []*model.Status, reqCards, defCards map[string][]templates.BoardCard) []templates.BoardColumn {
	defByPosition := make(map[int]*model.Status, len(defStatuses))
	for _, s := range defStatuses {
		defByPosition[s.Position] = s
	}
	cols := make([]templates.BoardColumn, 0, len(reqStatuses))
	for _, rs := range reqStatuses {
		col := templates.BoardColumn{
			Name:        rs.Name,
			ReqStatusID: rs.ID,
			IsClosed:    rs.IsClosed,
			IsActive:    rs.IsActive,
			Cards:       slices.Clone(reqCards[rs.ID]),
		}
		if ds, ok := defByPosition[rs.Position]; ok {
			col.DefectStatusID = ds.ID
			col.Cards = append(col.Cards, defCards[ds.ID]...)
		}
		sortCards(col.Cards)
		cols = append(cols, col)
	}
	return cols
}

// entityBoardColumns returns columns for a single entity type (split mode).
func entityBoardColumns(statuses []*model.Status, cards map[string][]templates.BoardCard, forRequirements bool) []templates.BoardColumn {
	cols := make([]templates.BoardColumn, 0, len(statuses))
	for _, s := range statuses {
		col := templates.BoardColumn{
			Name:     s.Name,
			IsClosed: s.IsClosed,
			IsActive: s.IsActive,
			Cards:    cards[s.ID],
		}
		if forRequirements {
			col.ReqStatusID = s.ID
		} else {
			col.DefectStatusID = s.ID
		}
		cols = append(cols, col)
	}
	return cols
}
