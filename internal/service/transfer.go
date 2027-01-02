// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"wiekko.net/internal/access"
	"wiekko.net/internal/model"
	"wiekko.net/internal/storage"
	"wiekko.net/internal/store"
)

// Transferring requirements, tasks and defects to another product of the
// server (FR-180). Requirements and tasks take everything below them along.
// A transfer is planned first: the plan names the new identifiers and
// everything an item loses, and is all a preview does. Applying it happens in
// one transaction, for all items or none.

// History of a transfer. The entry in the new product carries the old and the
// new identifier; the one left in the old product only the old one, since its
// readers may not know where the item went.
const (
	AuditActionTransfer    = "transfer"
	AuditActionTransferOut = "transfer_out"
)

// ErrTransferInvalid is returned for a transfer request that cannot be
// carried out as it is.
var ErrTransferInvalid = errors.New("the transfer is not possible")

// TransferRequest names what to transfer, and where.
type TransferRequest struct {
	ProductID string // the product the items are in
	TargetID  string // the product they move to
	// Items are IDs or identifiers ("DF-17", "FR-12"), of any mix of kinds.
	Items []string
	// Categories chooses categories of the target for requirements and tasks:
	// "FR=SR" files the items of the source category FR under SR, a plain
	// "SR" every item of that kind whose category has no counterpart.
	// Categories are given by prefix, name or ID.
	Categories []string
}

// TransferPlan is what a transfer does, or did.
type TransferPlan struct {
	Target *model.Product
	Items  []*TransferItem
	// Refused are the requested items that cannot be transferred. A transfer
	// with one of them does not take place.
	Refused []TransferRefusal
	// Missing are the source categories without a counterpart in the target;
	// one has to be chosen for each of them before the items can move.
	Missing []*model.Category
	// TargetCategories are the target's categories to choose from for those.
	TargetCategories []*model.Category
}

// TransferRefusal is a requested item that cannot be transferred, and why.
type TransferRefusal struct {
	Ref string // as requested
	Err error
}

// TransferLoss is a value an item does not keep.
type TransferLoss struct {
	Field string // "parent", "milestone", "sprint", "environment", "estimation", "assignee"
	Value string
}

// TransferLink is a link an item does not keep.
type TransferLink struct {
	Type  string // "component", "capability", "test_case", "document", "requirement", "task", "defect"
	Label string
}

// TransferItem is one item of a transfer.
type TransferItem struct {
	ID, Kind, Title string
	OldIdentifier   string
	NewIdentifier   string // "" while the category is missing
	// Along marks an item that moves because one above it does.
	Along                  bool
	StatusFrom, StatusTo   string
	CategoryFrom, Category string // names; empty for defects
	Cleared                []TransferLoss
	Links                  []TransferLink

	requirement *model.Requirement
	defect      *model.Defect
	category    *model.Category
	number      int
	returning   bool // had a number in the target before
	closes      bool // open before, closed in the target
	newStatusID string
	milestoneID string
	environment string
	estimation  string
	active      bool
	dropped     []*model.Assignment // assignees who are no members of the target
	linkIDs     []string            // defect links to remove
	unlink      []func(ctx context.Context) error
}

// TransferService moves items between products.
type TransferService struct {
	st      *store.Store
	blobs   storage.Store
	backlog *BacklogService
	authz   *Authorizer
}

// transferScope is the token scope an item of the kind needs.
func transferScope(kind string) access.Scope {
	return access.ScopeForOwnerType(kind)
}

// authorize checks that the user may move an item of the kind from one
// product to the other. Requirements and tasks need an owner of both; testers
// can file defects, so a defect needs an owner here and a tester there.
func (s *TransferService) authorize(ctx context.Context, user *model.User, req TransferRequest, kind string) error {
	if r := access.FromContext(ctx); !r.Allows(transferScope(kind), access.Write) {
		return fmt.Errorf("%w: token lacks write access to the %s scope", ErrForbidden, transferScope(kind))
	}
	targetRole := model.RoleOwner
	if kind == model.OwnerTypeDefect {
		targetRole = model.RoleTester
	}
	if _, err := s.authz.RequireRole(ctx, user, req.ProductID, model.RoleOwner); err != nil {
		return fmt.Errorf("%w: only a product owner can transfer a %s", ErrForbidden, kind)
	}
	if _, err := s.authz.RequireRole(ctx, user, req.TargetID, targetRole); err != nil {
		return fmt.Errorf("%w: transferring a %s needs at least the %s role in the target product", ErrForbidden, kind, targetRole)
	}
	return nil
}

// Targets lists the products the user can transfer an item of the kind to
// from productID, by name.
func (s *TransferService) Targets(ctx context.Context, user *model.User, productID, kind string) ([]*model.Product, error) {
	var all []*model.Product
	var err error
	if user.IsAdmin {
		all, err = s.st.Product.List(ctx)
	} else {
		roles, rerr := s.st.ProductRole.ListByUserID(ctx, user.ID)
		if rerr != nil {
			return nil, rerr
		}
		for _, r := range roles {
			p, perr := s.st.Product.GetByID(ctx, r.ProductID)
			if perr != nil {
				return nil, perr
			}
			all = append(all, p)
		}
	}
	if err != nil {
		return nil, err
	}
	var out []*model.Product
	for _, p := range all {
		if p.ID != productID && s.authorize(ctx, user, TransferRequest{ProductID: productID, TargetID: p.ID}, kind) == nil {
			out = append(out, p)
		}
	}
	slices.SortFunc(out, func(a, b *model.Product) int {
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	return out, nil
}

// Preview returns what the transfer would do. Nothing is changed.
func (s *TransferService) Preview(ctx context.Context, user *model.User, req TransferRequest) (*TransferPlan, error) {
	var plan *TransferPlan
	// In a transaction for one consistent view; it only reads.
	err := s.st.Tx.InTx(ctx, func(ctx context.Context) error {
		var err error
		plan, err = s.plan(ctx, user, req, false)
		return err
	})
	return plan, err
}

// Transfer moves the items, all of them or none.
func (s *TransferService) Transfer(ctx context.Context, user *model.User, req TransferRequest) (*TransferPlan, error) {
	var plan *TransferPlan
	var oldPaths, newPaths []string
	err := s.st.Tx.InTx(ctx, func(ctx context.Context) error {
		// Both sequences stand still while the numbers are assigned, in one
		// order for transfers in opposite directions.
		products := []string{req.ProductID, req.TargetID}
		slices.Sort(products)
		for _, id := range products {
			if err := lock(ctx, s.st.Tx, lockBacklogSequence(id)); err != nil {
				return err
			}
		}
		var err error
		if plan, err = s.plan(ctx, user, req, true); err != nil {
			return err
		}
		if len(plan.Refused) > 0 {
			r := plan.Refused[0]
			return fmt.Errorf("nothing was transferred, %s cannot be: %w", r.Ref, r.Err)
		}
		if len(plan.Missing) > 0 {
			names := make([]string, len(plan.Missing))
			for i, c := range plan.Missing {
				names[i] = c.Prefix + " (" + c.Name + ")"
			}
			return fmt.Errorf("%w: the target product has no category like %s; choose one of its %s categories instead",
				ErrTransferInvalid, strings.Join(names, ", "), plan.Missing[0].EntityType)
		}
		now := time.Now().UTC().Format(time.RFC3339)
		for _, it := range plan.Items {
			if err := s.move(ctx, user, req, it, now); err != nil {
				return fmt.Errorf("transfer %s: %w", it.OldIdentifier, err)
			}
			from, to, err := s.moveAttachments(ctx, req, it)
			oldPaths, newPaths = append(oldPaths, from...), append(newPaths, to...)
			if err != nil {
				return fmt.Errorf("transfer attachments of %s: %w", it.OldIdentifier, err)
			}
			if err := s.record(ctx, user, req, it, now); err != nil {
				return fmt.Errorf("record the transfer of %s: %w", it.OldIdentifier, err)
			}
		}
		return nil
	})
	// The files go last: whatever happens, the rows never point at a file
	// that has been removed.
	stale := oldPaths
	if err != nil {
		stale = newPaths
	}
	for _, path := range stale {
		if derr := s.blobs.Delete(context.WithoutCancel(ctx), path); derr != nil {
			slog.WarnContext(ctx, "failed to remove an attachment file after a transfer", "path", path, "err", derr)
		}
	}
	if err != nil {
		return nil, err
	}
	return plan, nil
}

// --- Planning ---

// transferTarget is what the plan needs to know about the target product.
type transferTarget struct {
	source, product *model.Product
	categories      map[string][]*model.Category // by kind
	statuses        map[string][]*model.Status   // by entity type
	milestones      []*model.Milestone
	environments    []*model.RuntimeEnvironment
	chosen          map[string]*model.Category // by source category ID
	fallback        map[string]*model.Category // by kind
}

func (s *TransferService) plan(ctx context.Context, user *model.User, req TransferRequest, lockItems bool) (*TransferPlan, error) {
	if _, err := s.authz.RequireRole(ctx, user, req.ProductID, model.RoleViewer); err != nil {
		return nil, err
	}
	if req.TargetID == "" {
		return nil, fmt.Errorf("%w: name the product to transfer to", ErrTransferInvalid)
	}
	if req.TargetID == req.ProductID {
		return nil, fmt.Errorf("%w: the items are in this product already", ErrTransferInvalid)
	}
	if _, err := uuid.Parse(req.TargetID); err != nil {
		return nil, fmt.Errorf("%w: %q is not a product ID", ErrTransferInvalid, req.TargetID)
	}
	if len(req.Items) == 0 {
		return nil, fmt.Errorf("%w: nothing is selected", ErrTransferInvalid)
	}
	if len(req.Items) > BulkMaxItems {
		return nil, ErrBulkTooMany
	}
	// One answer for a product that does not exist and one the user has no
	// access to, administrators aside.
	if _, err := s.authz.RequireRole(ctx, user, req.TargetID, model.RoleViewer); err != nil {
		if errors.Is(err, ErrTwoFactorRequired) {
			return nil, err
		}
		return nil, fmt.Errorf("%w: no access to the target product", ErrForbidden)
	}
	target, err := s.loadTarget(ctx, req)
	if err != nil {
		return nil, err
	}

	plan := &TransferPlan{Target: target.product}
	moving := map[string]*TransferItem{}
	for _, ref := range req.Items {
		if err := s.collect(ctx, user, req, ref, lockItems, moving, plan); err != nil {
			return nil, err
		}
	}
	missing := map[string]bool{}
	for _, it := range plan.Items {
		if err := s.adapt(ctx, req, target, it, moving); err != nil {
			return nil, err
		}
		if it.requirement != nil && it.category == nil && !missing[it.requirement.CategoryID] {
			missing[it.requirement.CategoryID] = true
			c, err := s.st.Category.GetByID(ctx, it.requirement.CategoryID)
			if err != nil {
				return nil, err
			}
			if len(target.categories[it.Kind]) == 0 {
				return nil, fmt.Errorf("%w: the target product has no %s categories", ErrTransferInvalid, it.Kind)
			}
			plan.Missing = append(plan.Missing, c)
		}
	}
	for _, kind := range []string{model.RequirementKindRequirement, model.RequirementKindTask} {
		if !slices.ContainsFunc(plan.Missing, func(c *model.Category) bool { return c.EntityType == kind }) {
			continue
		}
		plan.TargetCategories = append(plan.TargetCategories, target.categories[kind]...)
	}
	if err := s.number(ctx, req, target, plan.Items); err != nil {
		return nil, err
	}
	return plan, nil
}

func (s *TransferService) loadTarget(ctx context.Context, req TransferRequest) (*transferTarget, error) {
	t := &transferTarget{
		categories: map[string][]*model.Category{}, statuses: map[string][]*model.Status{},
		chosen: map[string]*model.Category{}, fallback: map[string]*model.Category{},
	}
	var err error
	if t.source, err = s.st.Product.GetByID(ctx, req.ProductID); err != nil {
		return nil, err
	}
	if t.product, err = s.st.Product.GetByID(ctx, req.TargetID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("%w: target product", ErrNotFound)
		}
		return nil, err
	}
	sourceCategories := map[string][]*model.Category{}
	for _, kind := range []string{model.RequirementKindRequirement, model.RequirementKindTask} {
		if t.categories[kind], err = s.st.Category.ListByProductID(ctx, req.TargetID, kind); err != nil {
			return nil, err
		}
		if sourceCategories[kind], err = s.st.Category.ListByProductID(ctx, req.ProductID, kind); err != nil {
			return nil, err
		}
	}
	for _, et := range []string{model.RequirementKindRequirement, model.OwnerTypeDefect} {
		if t.statuses[et], err = s.st.Status.ListByProductID(ctx, req.TargetID, et); err != nil {
			return nil, err
		}
	}
	if t.milestones, err = s.st.Milestone.ListByProductID(ctx, req.TargetID); err != nil {
		return nil, err
	}
	if t.environments, err = s.st.RuntimeEnvironment.ListByProductID(ctx, req.TargetID); err != nil {
		return nil, err
	}
	return t, t.choose(req.Categories, sourceCategories)
}

// findCategory finds a category by ID, prefix or name.
func findCategory(categories []*model.Category, ref string) *model.Category {
	for _, match := range []func(c *model.Category) bool{
		func(c *model.Category) bool { return c.ID == ref },
		func(c *model.Category) bool { return strings.EqualFold(c.Prefix, ref) },
		func(c *model.Category) bool { return strings.EqualFold(c.Name, ref) },
	} {
		if i := slices.IndexFunc(categories, match); i >= 0 {
			return categories[i]
		}
	}
	return nil
}

// choose reads the categories the user has chosen.
func (t *transferTarget) choose(choices []string, source map[string][]*model.Category) error {
	for _, choice := range choices {
		from, to, mapped := strings.Cut(choice, "=")
		if !mapped {
			from, to = "", choice
		}
		from, to = strings.TrimSpace(from), strings.TrimSpace(to)
		if to == "" {
			continue
		}
		known, used := !mapped, false
		for _, kind := range []string{model.RequirementKindRequirement, model.RequirementKindTask} {
			c := findCategory(t.categories[kind], to)
			if !mapped {
				if c != nil {
					t.fallback[kind], used = c, true
				}
				continue
			}
			if src := findCategory(source[kind], from); src != nil {
				known = true
				if c != nil {
					t.chosen[src.ID], used = c, true
				}
			}
		}
		switch {
		case !known:
			return fmt.Errorf("%w: this product has no requirement or task category %q", ErrTransferInvalid, from)
		case !used:
			return fmt.Errorf("%w: the target product has no suitable category %q", ErrTransferInvalid, to)
		}
	}
	return nil
}

// collect adds the item ref names, with everything below it, to the plan, or
// to its refusals.
func (s *TransferService) collect(ctx context.Context, user *model.User, req TransferRequest, ref string, lockItems bool, moving map[string]*TransferItem, plan *TransferPlan) error {
	refuse := func(err error) error {
		plan.Refused = append(plan.Refused, TransferRefusal{Ref: ref, Err: err})
		return nil
	}
	id, kind, err := s.resolve(ctx, user, req.ProductID, ref)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return refuse(err)
		}
		return err
	}
	if err := s.authorize(ctx, user, req, kind); err != nil {
		return refuse(err)
	}
	if it, ok := moving[id]; ok {
		it.Along = false // asked for, not only moving along
		return nil
	}

	hold := func(id string) error {
		if !lockItems {
			return nil
		}
		// As whoever attaches something to the item, and whoever edits it.
		if err := lock(ctx, s.st.Tx, lockOwner(id)); err != nil {
			return err
		}
		return lock(ctx, s.st.Tx, lockEntity(id))
	}
	if kind == model.OwnerTypeDefect {
		if err := hold(id); err != nil {
			return err
		}
		d, err := s.st.Defect.GetByID(ctx, id)
		if err != nil {
			return err
		}
		if d.ProductID != req.ProductID {
			return refuse(ErrNotFound)
		}
		it := &TransferItem{ID: d.ID, Kind: kind, Title: d.Title, OldIdentifier: d.Identifier, defect: d}
		moving[id] = it
		plan.Items = append(plan.Items, it)
		return nil
	}

	var add func(id string, along bool, depth int) error
	add = func(id string, along bool, depth int) error {
		if depth > maxParentDepth {
			return errors.New("child items are nested too deeply")
		}
		if _, ok := moving[id]; ok {
			return nil
		}
		// Locked before its children are read, so that none is added below it
		// meanwhile.
		if err := hold(id); err != nil {
			return err
		}
		r, err := s.st.Requirement.GetByID(ctx, id)
		if err != nil {
			return err
		}
		if r.ProductID != req.ProductID {
			return ErrNotFound
		}
		// Below a requirement can be tasks, whose permission is the same.
		cat, err := s.st.Category.GetByID(ctx, r.CategoryID)
		if err != nil {
			return err
		}
		it := &TransferItem{ID: r.ID, Kind: r.Kind, Title: r.Title, Along: along, requirement: r,
			OldIdentifier: model.EntityIdentifier(cat.Prefix, r.SequenceNumber), CategoryFrom: cat.Name}
		moving[id] = it
		plan.Items = append(plan.Items, it)
		children, err := s.st.Requirement.ListByParentID(ctx, id)
		if err != nil {
			return err
		}
		for _, child := range children {
			if err := add(child.ID, true, depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	return add(id, false, 0)
}

// resolve finds the item an ID or identifier names, and its kind.
func (s *TransferService) resolve(ctx context.Context, user *model.User, productID, ref string) (id, kind string, err error) {
	ref = strings.TrimSpace(ref)
	if prefix, _, ok := parseRef(ref); ok {
		if prefix == s.backlog.defectPrefix(ctx, productID) {
			id, err = s.backlog.ResolveDefectRef(ctx, user, productID, ref)
			return id, model.OwnerTypeDefect, err
		}
		if id, err = s.backlog.ResolveRequirementRef(ctx, user, productID, ref); err != nil {
			// An item that left may have had another prefix than the
			// product's defects have now.
			var moved *MovedError
			if !errors.As(err, &moved) {
				if _, derr := s.backlog.ResolveDefectRef(ctx, user, productID, ref); errors.As(derr, &moved) {
					err = derr
				}
			}
			return "", "", err
		}
	} else if _, perr := uuid.Parse(ref); perr != nil {
		return "", "", fmt.Errorf("%w: %q is no identifier of a requirement, task or defect", ErrNotFound, ref)
	} else {
		id = ref
	}
	r, err := s.st.Requirement.GetByID(ctx, id)
	if err == nil && r.ProductID == productID {
		return id, r.Kind, nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", "", err
	}
	d, err := s.st.Defect.GetByID(ctx, id)
	if err == nil && d.ProductID == productID {
		return id, model.OwnerTypeDefect, nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", "", err
	}
	if moved := s.backlog.movedItem(ctx, user, productID, id); moved != nil {
		return "", "", moved
	}
	return "", "", fmt.Errorf("%w: no such requirement, task or defect", ErrNotFound)
}

// adapt works out an item's fields in the target and what it loses.
func (s *TransferService) adapt(ctx context.Context, req TransferRequest, t *transferTarget, it *TransferItem, moving map[string]*TransferItem) error {
	cleared := func(field, value string) {
		it.Cleared = append(it.Cleared, TransferLoss{Field: field, Value: value})
	}
	var statusID, milestoneID, sprintID, environmentID, estimation string
	var archived bool
	statusType := model.RequirementKindRequirement // tasks share it
	if r := it.requirement; r != nil {
		statusID, milestoneID, sprintID, estimation, archived = r.StatusID, r.MilestoneID, r.SprintID, r.Estimation, r.Archived()
		if r.ParentID != "" && moving[r.ParentID] == nil {
			label, err := s.requirementLabel(ctx, r.ParentID)
			if err != nil {
				return err
			}
			cleared("parent", label)
		}
		if err := s.adaptCategory(ctx, t, it); err != nil {
			return err
		}
	} else {
		d := it.defect
		statusType = model.OwnerTypeDefect
		statusID, milestoneID, sprintID, environmentID, estimation, archived = d.StatusID, d.MilestoneID, d.SprintID, d.EnvironmentID, d.Estimation, d.Archived()
	}

	if err := s.adaptStatus(ctx, t, it, statusType, statusID, archived); err != nil {
		return err
	}
	if milestoneID != "" {
		m, err := s.st.Milestone.GetByID(ctx, milestoneID)
		if err != nil {
			return err
		}
		if i := slices.IndexFunc(t.milestones, func(o *model.Milestone) bool { return strings.EqualFold(o.Name, m.Name) }); i >= 0 {
			it.milestoneID = t.milestones[i].ID
		} else {
			cleared("milestone", m.Name)
		}
	}
	if sprintID != "" {
		sp, err := s.st.Sprint.GetByID(ctx, sprintID)
		if err != nil {
			return err
		}
		cleared("sprint", sp.Name)
	}
	if environmentID != "" {
		env, err := s.st.RuntimeEnvironment.GetByID(ctx, environmentID)
		if err != nil {
			return err
		}
		if i := slices.IndexFunc(t.environments, func(o *model.RuntimeEnvironment) bool { return strings.EqualFold(o.Name, env.Name) }); i >= 0 {
			it.environment = t.environments[i].ID
		} else {
			cleared("environment", env.Name)
		}
	}
	if estimation != "" {
		if t.source.EstimationMode == t.product.EstimationMode {
			it.estimation = estimation
		} else {
			cleared("estimation", estimation)
		}
	}
	if err := s.adaptAssignees(ctx, req, it, cleared); err != nil {
		return err
	}
	return s.adaptLinks(ctx, t, it, moving)
}

func (s *TransferService) adaptCategory(ctx context.Context, t *transferTarget, it *TransferItem) error {
	from, err := s.st.Category.GetByID(ctx, it.requirement.CategoryID)
	if err != nil {
		return err
	}
	candidates := t.categories[it.Kind]
	it.category = t.chosen[from.ID]
	for _, match := range []func(c *model.Category) bool{
		func(c *model.Category) bool { return strings.EqualFold(c.Name, from.Name) },
		func(c *model.Category) bool { return strings.EqualFold(c.Prefix, from.Prefix) },
	} {
		if it.category != nil {
			break
		}
		if i := slices.IndexFunc(candidates, match); i >= 0 {
			it.category = candidates[i]
		}
	}
	if it.category == nil {
		it.category = t.fallback[it.Kind]
	}
	if it.category != nil {
		it.Category = it.category.Name
	}
	return nil
}

// adaptStatus picks the status in the target: the one of the same name, else
// the first open or closed one to match. An item arrives inactive, so in a
// kanban product an open one skips the active columns, unless all are.
func (s *TransferService) adaptStatus(ctx context.Context, t *transferTarget, it *TransferItem, statusType, statusID string, archived bool) error {
	from := &model.Status{} // no status counts as open
	if statusID != "" {
		var err error
		if from, err = s.st.Status.GetByID(ctx, statusID); err != nil {
			return err
		}
	}
	statuses := t.statuses[statusType]
	first := func(ok func(st *model.Status) bool) *model.Status {
		if i := slices.IndexFunc(statuses, ok); i >= 0 {
			return statuses[i]
		}
		return nil
	}
	to := first(func(st *model.Status) bool {
		// Archived items are always closed (FR-155).
		return strings.EqualFold(st.Name, from.Name) && (st.IsClosed || !archived)
	})
	if to == nil {
		to = first(func(st *model.Status) bool { return st.IsClosed == from.IsClosed })
	}
	if to == nil && archived {
		return fmt.Errorf("%w: the target product has no closed status for %s, which is archived", ErrTransferInvalid, it.OldIdentifier)
	}
	if to == nil && len(statuses) > 0 {
		to = statuses[0]
	}
	kanban := t.product.WorkflowMode == model.WorkflowModeKanban
	if kanban && to != nil && !to.IsClosed && to.IsActive {
		if st := first(func(st *model.Status) bool { return !st.IsClosed && !st.IsActive }); st != nil {
			to = st
		} else {
			to = first(func(st *model.Status) bool { return !st.IsClosed })
		}
	}
	it.StatusFrom = from.Name
	if to != nil {
		it.StatusTo, it.newStatusID = to.Name, to.ID
		it.closes = !from.IsClosed && to.IsClosed
		it.active = kanban && to.IsActive
	}
	return nil
}

func (s *TransferService) adaptAssignees(ctx context.Context, req TransferRequest, it *TransferItem, cleared func(field, value string)) error {
	list := s.st.Requirement.ListAssignees
	if it.defect != nil {
		list = s.st.Defect.ListAssignees
	}
	assignees, err := list(ctx, it.ID)
	if err != nil {
		return err
	}
	for _, a := range assignees {
		_, err := s.st.ProductRole.GetByUserAndProduct(ctx, a.UserID, req.TargetID)
		if err == nil {
			continue
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		u, err := s.st.User.GetByID(ctx, a.UserID)
		if err != nil {
			return err
		}
		it.dropped = append(it.dropped, a)
		cleared("assignee", u.DisplayName)
	}
	return nil
}

func (s *TransferService) requirementLabel(ctx context.Context, id string) (string, error) {
	r, err := s.st.Requirement.GetByID(ctx, id)
	if err != nil {
		return "", err
	}
	c, err := s.st.Category.GetByID(ctx, r.CategoryID)
	if err != nil {
		return "", err
	}
	return model.EntityIdentifier(c.Prefix, r.SequenceNumber) + " " + r.Title, nil
}

// adaptLinks finds the links that cannot move: all but those between two
// items of the same transfer.
func (s *TransferService) adaptLinks(ctx context.Context, t *transferTarget, it *TransferItem, moving map[string]*TransferItem) error {
	lose := func(linkType, label string, unlink func(ctx context.Context) error) {
		it.Links = append(it.Links, TransferLink{Type: linkType, Label: label})
		it.unlink = append(it.unlink, unlink)
	}
	if it.defect != nil {
		links, err := s.st.Defect.ListLinks(ctx, it.ID)
		if err != nil {
			return err
		}
		for _, l := range links {
			if l.TargetType == model.DefectLinkTargetRequirement && moving[l.TargetID] != nil {
				continue
			}
			linkType, label, err := s.linkTarget(ctx, l)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			unlink := func(ctx context.Context) error { return s.st.Defect.RemoveLink(ctx, l.ID) }
			if err != nil { // the target is gone; nobody misses the link
				it.unlink = append(it.unlink, unlink)
				continue
			}
			lose(linkType, label, unlink)
		}
		return nil
	}

	capabilities, err := s.st.Capability.ListCapabilitiesByRequirement(ctx, it.ID)
	if err != nil {
		return err
	}
	for _, l := range capabilities {
		c, err := s.st.Capability.GetByID(ctx, l.CapabilityID)
		if err != nil {
			return err
		}
		lose("capability", c.Name, func(ctx context.Context) error {
			return s.st.Capability.UnlinkRequirement(ctx, c.ID, it.ID)
		})
	}
	tests, err := s.st.TestCase.ListTestCaseLinksByRequirement(ctx, it.ID)
	if err != nil {
		return err
	}
	for _, l := range tests {
		tc, err := s.st.TestCase.GetByID(ctx, l.TestCaseID)
		if err != nil {
			return err
		}
		lose("test_case", tc.Title, func(ctx context.Context) error {
			return s.st.TestCase.UnlinkRequirement(ctx, tc.ID, it.ID)
		})
	}
	documents, err := s.st.Document.ListByTarget(ctx, model.DocumentLinkRequirement, it.ID)
	if err != nil {
		return err
	}
	for _, d := range documents {
		lose("document", model.EntityIdentifier(t.source.DocumentPrefix, d.SequenceNumber)+" "+d.Title, func(ctx context.Context) error {
			return s.st.Document.Unlink(ctx, d.ID, model.DocumentLinkRequirement, it.ID)
		})
	}
	defects, err := s.st.Defect.ListLinksByTarget(ctx, model.DefectLinkTargetRequirement, it.ID)
	if err != nil {
		return err
	}
	for _, l := range defects {
		if moving[l.DefectID] != nil {
			continue
		}
		d, err := s.st.Defect.GetByID(ctx, l.DefectID)
		if err != nil {
			return err
		}
		lose("defect", d.Identifier+" "+d.Title, func(ctx context.Context) error {
			return s.st.Defect.RemoveLink(ctx, l.ID)
		})
	}
	return nil
}

// linkTarget names what a defect is linked to.
func (s *TransferService) linkTarget(ctx context.Context, l *model.DefectLink) (linkType, label string, err error) {
	switch l.TargetType {
	case model.DefectLinkTargetComponent:
		c, err := s.st.Component.GetByID(ctx, l.TargetID)
		if err != nil {
			return "", "", err
		}
		return "component", c.Name, nil
	case model.DefectLinkTargetCapability:
		c, err := s.st.Capability.GetByID(ctx, l.TargetID)
		if err != nil {
			return "", "", err
		}
		return "capability", c.Name, nil
	case model.DefectLinkTargetTestCase:
		tc, err := s.st.TestCase.GetByID(ctx, l.TargetID)
		if err != nil {
			return "", "", err
		}
		return "test_case", tc.Title, nil
	default:
		r, err := s.st.Requirement.GetByID(ctx, l.TargetID)
		if err != nil {
			return "", "", err
		}
		label, err := s.requirementLabel(ctx, r.ID)
		return r.Kind, label, err
	}
}

// number assigns the numbers in the target: an item that was there before
// gets its old one back, then those move with their number whose number is
// free, and the rest continue the sequence.
func (s *TransferService) number(ctx context.Context, req TransferRequest, t *transferTarget, items []*TransferItem) error {
	taken, err := s.st.Transfer.TakenNumbers(ctx, req.TargetID)
	if err != nil {
		return err
	}
	for _, it := range items {
		before, err := s.st.Transfer.Get(ctx, req.TargetID, it.ID)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		it.number, it.returning = before.SequenceNumber, true
	}
	for _, it := range items {
		if n := it.oldNumber(); it.number == 0 && !taken[n] {
			it.number, taken[n] = n, true
		}
	}
	next := 1
	for n := range taken {
		next = max(next, n+1)
	}
	for _, it := range items {
		if it.number == 0 {
			it.number = next
			next++
		}
		switch {
		case it.defect != nil:
			it.NewIdentifier = model.EntityIdentifier(t.product.DefectPrefix, it.number)
		case it.category != nil:
			it.NewIdentifier = model.EntityIdentifier(it.category.Prefix, it.number)
		}
	}
	return nil
}

func (it *TransferItem) oldNumber() int {
	if it.defect != nil {
		return it.defect.SequenceNumber
	}
	return it.requirement.SequenceNumber
}

// --- Applying ---

// move puts one item into the target product as planned.
func (s *TransferService) move(ctx context.Context, user *model.User, req TransferRequest, it *TransferItem, now string) error {
	for _, unlink := range it.unlink {
		if err := unlink(ctx); err != nil {
			return fmt.Errorf("remove link: %w", err)
		}
	}
	prefix, _, _ := strings.Cut(it.OldIdentifier, "-")
	if err := s.st.Transfer.Record(ctx, &model.TransferredItem{
		ProductID: req.ProductID, ItemID: it.ID, Kind: it.Kind, Prefix: prefix,
		SequenceNumber: it.oldNumber(), CreatedAt: now,
	}); err != nil {
		return err
	}
	if it.returning {
		if err := s.st.Transfer.Forget(ctx, req.TargetID, it.ID); err != nil {
			return err
		}
	}

	unassign := s.st.Requirement.Unassign
	if d := it.defect; d != nil {
		unassign = s.st.Defect.Unassign
		d.ProductID, d.SequenceNumber, d.StatusID, d.MilestoneID = req.TargetID, it.number, it.newStatusID, it.milestoneID
		d.SprintID, d.EnvironmentID, d.Estimation = "", it.environment, it.estimation
		d.IsActive, d.UpdatedAt, d.Identifier = it.active, now, it.NewIdentifier
		if err := s.st.Transfer.MoveDefect(ctx, d); err != nil {
			return err
		}
	} else {
		r := it.requirement
		r.ProductID, r.SequenceNumber, r.CategoryID, r.StatusID = req.TargetID, it.number, it.category.ID, it.newStatusID
		r.MilestoneID, r.SprintID, r.Estimation = it.milestoneID, "", it.estimation
		r.IsActive, r.UpdatedAt = it.active, now
		if slices.ContainsFunc(it.Cleared, func(l TransferLoss) bool { return l.Field == "parent" }) {
			r.ParentID = ""
		}
		if err := s.st.Transfer.MoveRequirement(ctx, r); err != nil {
			return err
		}
	}
	if err := s.st.Transfer.MoveHistory(ctx, it.Kind, it.ID, req.ProductID, req.TargetID); err != nil {
		return err
	}
	if err := s.st.Transfer.MoveComments(ctx, it.Kind, it.ID, req.TargetID); err != nil {
		return err
	}
	for _, a := range it.dropped {
		if err := unassign(ctx, it.ID, a.UserID); err != nil {
			return err
		}
		if err := s.st.Audit.Create(ctx, &model.AuditEntry{
			ID: uuid.New().String(), ProductID: req.TargetID, EntityType: it.Kind, EntityID: it.ID, UserID: user.ID,
			Action: AuditActionUnassign, FieldName: AuditFieldAssignee, OldValue: a.UserID, CreatedAt: now,
		}); err != nil {
			return err
		}
	}
	if it.closes && it.defect != nil && s.backlog.retester != nil {
		// Its status is a closed one in the target (FR-123).
		return s.backlog.retester.MarkResultsForRetest(ctx, it.ID, user.ID)
	}
	return nil
}

// moveAttachments copies the files of an item into the target's storage and
// points its attachments there. It returns the files that are obsolete when
// the transfer succeeds and those that are when it fails.
func (s *TransferService) moveAttachments(ctx context.Context, req TransferRequest, it *TransferItem) (oldPaths, newPaths []string, err error) {
	attachments, err := s.st.Attachment.ListByOwner(ctx, req.ProductID, it.Kind, it.ID)
	if err != nil {
		return nil, nil, err
	}
	for _, a := range attachments {
		path, err := s.blobs.Copy(ctx, a.StoragePath, req.TargetID, a.ID)
		switch {
		case errors.Is(err, storage.ErrNotFound):
			// Lost before; the attachment moves as it is.
			slog.WarnContext(ctx, "the file of a transferred attachment is missing", "attachment", a.ID)
			path = a.StoragePath
		case err != nil:
			return oldPaths, newPaths, err
		default:
			oldPaths, newPaths = append(oldPaths, a.StoragePath), append(newPaths, path)
		}
		if err := s.st.Transfer.MoveAttachment(ctx, a.ID, req.TargetID, path); err != nil {
			return oldPaths, newPaths, err
		}
	}
	return oldPaths, newPaths, nil
}

// record writes the transfer into the history of both products, and what the
// item lost into a comment.
func (s *TransferService) record(ctx context.Context, user *model.User, req TransferRequest, it *TransferItem, now string) error {
	for _, e := range []*model.AuditEntry{
		{ProductID: req.TargetID, Action: AuditActionTransfer, OldValue: it.OldIdentifier, NewValue: it.NewIdentifier},
		{ProductID: req.ProductID, Action: AuditActionTransferOut, OldValue: it.OldIdentifier},
	} {
		e.ID, e.EntityType, e.EntityID, e.UserID = uuid.New().String(), it.Kind, it.ID, user.ID
		e.FieldName, e.CreatedAt = "identifier", now
		if err := s.st.Audit.Create(ctx, e); err != nil {
			return err
		}
	}
	body := it.comment()
	if body == "" {
		return nil
	}
	c := &model.Comment{
		ID: uuid.New().String(), ProductID: req.TargetID, OwnerType: it.Kind, OwnerID: it.ID,
		UserID: user.ID, Body: body, CreatedAt: now, UpdatedAt: now,
	}
	if err := s.st.Comment.Create(ctx, c); err != nil {
		return err
	}
	return s.st.Audit.Create(ctx, &model.AuditEntry{
		ID: uuid.New().String(), ProductID: req.TargetID, EntityType: "comment", EntityID: c.ID,
		UserID: user.ID, Action: "create", CreatedAt: now,
	})
}

// comment lists the links and values the item lost, or is empty if there are
// none. It does not name the product the item comes from, which readers in
// the target may not know, nor assignees: the history has those.
func (it *TransferItem) comment() string {
	var lines []string
	for _, l := range it.Cleared {
		if l.Field != "assignee" {
			lines = append(lines, "- "+transferLabel(l.Field)+": "+l.Value)
		}
	}
	for _, l := range it.Links {
		lines = append(lines, "- "+transferLabel(l.Type)+": "+l.Label)
	}
	if len(lines) == 0 {
		return ""
	}
	return fmt.Sprintf("Transferred from another product, where this was %s. These links and values could not move along:\n\n%s",
		it.OldIdentifier, strings.Join(lines, "\n"))
}

// transferLabel words a field or link type: "test_case" → "Test case".
func transferLabel(field string) string {
	field = strings.ReplaceAll(field, "_", " ")
	return strings.ToUpper(field[:1]) + field[1:]
}
