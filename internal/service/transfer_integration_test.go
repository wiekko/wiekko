// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package service

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"

	"wiekko.net/internal/access"
	"wiekko.net/internal/database/dbtest"
	"wiekko.net/internal/model"
	"wiekko.net/internal/store"
)

// Transferring items to another product (FR-180) on a real database.

// transferEnv is a result-defects environment with a second product.
type transferEnv struct {
	*resultDefectsEnv
	target *model.Product
	ctx    context.Context
}

func newTransferEnv(t *testing.T, driver string, conn *sql.DB) *transferEnv {
	t.Helper()
	e := &transferEnv{resultDefectsEnv: newResultDefectsEnv(t, driver, conn), ctx: context.Background()}
	e.target = e.newProduct("Server")
	return e
}

func (e *transferEnv) must(err error) {
	e.t.Helper()
	if err != nil {
		e.t.Fatal(err)
	}
}

func (e *transferEnv) newProduct(name string) *model.Product {
	e.t.Helper()
	p, err := e.svc.Product.Create(e.ctx, e.owner, CreateProductInput{Name: name, WorkflowMode: model.WorkflowModeKanban})
	e.must(err)
	return p
}

func (e *transferEnv) item(productID, kind, title, parentID string) *model.Requirement {
	e.t.Helper()
	r, err := e.svc.Backlog.CreateRequirement(e.ctx, e.owner, CreateRequirementInput{ProductID: productID, Kind: kind, Title: title, ParentID: parentID})
	e.must(err)
	return r
}

func (e *transferEnv) request(items ...string) TransferRequest {
	return TransferRequest{ProductID: e.product.ID, TargetID: e.target.ID, Items: items}
}

func (e *transferEnv) transfer(items ...string) *TransferPlan {
	e.t.Helper()
	plan, err := e.svc.Transfer.Transfer(e.ctx, e.owner, e.request(items...))
	e.must(err)
	return plan
}

func lossList(it *TransferItem) []string {
	var out []string
	for _, l := range it.Cleared {
		out = append(out, l.Field+"="+l.Value)
	}
	for _, l := range it.Links {
		out = append(out, l.Type+"="+l.Label)
	}
	return out
}

// TestTransferMovesEverything moves a requirement with its subtree, comments,
// attachments and history, drops what cannot move and records it.
func TestTransferMovesEverything(t *testing.T) {
	dbtest.Each(t, func(t *testing.T, driver string, conn *sql.DB) {
		e := newTransferEnv(t, driver, conn)
		src, dst := e.product.ID, e.target.ID

		top := e.item(src, "requirement", "Umbrella", "")
		req := e.item(src, "requirement", "Sync protocol", top.ID)
		task := e.item(src, "task", "Write it down", req.ID)
		stays := e.defect("Unrelated break")
		goes := e.defect("Sync breaks")
		capa, err := e.svc.Component.CreateCapability(e.ctx, e.owner, CreateCapabilityInput{ProductID: src, Name: "Syncing"})
		e.must(err)
		e.must(e.svc.Component.LinkRequirementToCapability(e.ctx, e.owner, src, capa.ID, req.ID))
		e.must(e.svc.Testing.LinkRequirement(e.ctx, e.owner, src, e.testCase, req.ID, ""))
		for _, d := range []string{stays, goes} {
			e.must(e.svc.Backlog.AddDefectLink(e.ctx, e.owner, src, d, model.DefectLinkTargetRequirement, req.ID))
		}
		v2, err := e.svc.Milestone.CreateMilestone(e.ctx, e.owner, CreateMilestoneInput{ProductID: src, Name: "v2"})
		e.must(err)
		v3, err := e.svc.Milestone.CreateMilestone(e.ctx, e.owner, CreateMilestoneInput{ProductID: src, Name: "v3"})
		e.must(err)
		v2there, err := e.svc.Milestone.CreateMilestone(e.ctx, e.owner, CreateMilestoneInput{ProductID: dst, Name: "V2"})
		e.must(err)
		_, err = e.svc.Backlog.UpdateRequirement(e.ctx, e.owner, src, req.ID, UpdateRequirementInput{MilestoneID: &v2.ID})
		e.must(err)
		_, err = e.svc.Backlog.UpdateRequirement(e.ctx, e.owner, src, task.ID, UpdateRequirementInput{MilestoneID: &v3.ID})
		e.must(err)
		e.must(e.svc.Backlog.AssignRequirement(e.ctx, e.owner, src, req.ID, e.dev.ID))
		comment, err := e.svc.Discussion.CreateComment(e.ctx, e.dev, src, "requirement", req.ID, "Mind the clocks")
		e.must(err)
		att, err := e.svc.Discussion.CreateAttachment(e.ctx, e.owner, src, CreateAttachmentInput{
			OwnerType: "task", OwnerID: task.ID, Filename: "notes.txt", ContentType: "text/plain", Content: strings.NewReader("tick tock")})
		e.must(err)
		before, err := e.svc.Audit.ListByEntity(e.ctx, e.owner, src, "requirement", req.ID)
		e.must(err)

		// The target has the requirement's number in use already.
		for e.item(dst, "task", "Filler", "").SequenceNumber < req.SequenceNumber {
		}

		preview, err := e.svc.Transfer.Preview(e.ctx, e.owner, e.request(req.ID, "DF-"+itoa(e.defectNumber(goes))))
		e.must(err)
		if got := e.reload(t, req.ID); got.ProductID != src {
			t.Fatal("the preview moved the item")
		}
		plan := e.transfer(req.ID, goes)
		if len(plan.Items) != 3 || len(preview.Items) != 3 {
			t.Fatalf("items = %d, previewed %d, want 3", len(plan.Items), len(preview.Items))
		}
		for i, it := range plan.Items {
			if p := preview.Items[i]; p.NewIdentifier != it.NewIdentifier || !slices.Equal(lossList(p), lossList(it)) {
				t.Errorf("preview of %s: %s %v, done: %s %v", it.OldIdentifier, p.NewIdentifier, lossList(p), it.NewIdentifier, lossList(it))
			}
		}
		moved, movedTask := plan.Items[0], plan.Items[1]
		wantLost := []string{"parent=" + preview.Items[0].Cleared[0].Value, "assignee=dev", "capability=Syncing", "test_case=Login works", "defect=DF-" + itoa(e.defectNumber(stays)) + " Unrelated break"}
		if got := lossList(moved); !slices.Equal(got, wantLost) {
			t.Errorf("lost = %v, want %v", got, wantLost)
		}
		if got := lossList(movedTask); !slices.Equal(got, []string{"milestone=v3"}) || !movedTask.Along {
			t.Errorf("task: lost %v, along %v", got, movedTask.Along)
		}

		r, err := e.svc.Backlog.GetRequirement(e.ctx, e.owner, dst, req.ID)
		e.must(err)
		if r.ParentID != "" || r.MilestoneID != v2there.ID || r.SequenceNumber == req.SequenceNumber || r.CreatedAt != req.CreatedAt {
			t.Errorf("moved requirement = %+v", r)
		}
		tk, err := e.svc.Backlog.GetRequirement(e.ctx, e.owner, dst, task.ID)
		e.must(err)
		// Numbers that are free stay, whatever else has to change.
		if tk.ParentID != req.ID || tk.MilestoneID != "" || tk.SequenceNumber != task.SequenceNumber {
			t.Errorf("moved task = %+v, had number %d", tk, task.SequenceNumber)
		}
		if _, err := e.svc.Backlog.GetRequirement(e.ctx, e.owner, src, req.ID); !errors.Is(err, ErrNotFound) {
			t.Errorf("still in the old product: %v", err)
		}
		links, err := e.st.Defect.ListLinks(e.ctx, goes)
		e.must(err)
		if len(links) != 1 || links[0].TargetID != req.ID {
			t.Errorf("link between two transferred items = %v", links)
		}
		if links, _ := e.st.Defect.ListLinks(e.ctx, stays); len(links) != 0 {
			t.Errorf("links across products: %v", links)
		}

		comments, err := e.svc.Discussion.ListComments(e.ctx, e.owner, dst, "requirement", req.ID)
		e.must(err)
		if len(comments) != 2 {
			t.Fatalf("comments = %d, want the old one and the summary", len(comments))
		}
		for _, c := range comments {
			if c.ID == comment.ID {
				if c.UserID != e.dev.ID || c.CreatedAt != comment.CreatedAt || c.Body != comment.Body {
					t.Errorf("moved comment = %+v", c)
				}
				continue
			}
			for _, want := range []string{"Capability: Syncing", "Test case: Login works", "Unrelated break", "Parent: "} {
				if !strings.Contains(c.Body, want) {
					t.Errorf("summary misses %q: %s", want, c.Body)
				}
			}
			if strings.Contains(c.Body, e.product.Name) || strings.Contains(c.Body, "dev") {
				t.Errorf("summary names the old product or a person: %s", c.Body)
			}
		}

		// A removed source product takes nothing of the moved items along.
		history, err := e.svc.Audit.ListByEntity(e.ctx, e.owner, dst, "requirement", req.ID)
		e.must(err)
		for _, old := range before {
			if !slices.ContainsFunc(history, func(h *model.AuditEntry) bool {
				return h.ID == old.ID && h.UserID == old.UserID && h.CreatedAt == old.CreatedAt
			}) {
				t.Errorf("history entry %s %s did not move", old.Action, old.FieldName)
			}
		}
		if slices.ContainsFunc(history, func(h *model.AuditEntry) bool { return h.Action == AuditActionTransferOut }) {
			t.Error("the new product shows the old product's entry")
		}
		e.must(e.svc.Product.Delete(e.ctx, e.owner, src))
		_, content, err := e.svc.Discussion.OpenAttachment(e.ctx, e.owner, dst, att.ID)
		e.must(err)
		data, err := io.ReadAll(content)
		_ = content.Close()
		if err != nil || string(data) != "tick tock" {
			t.Errorf("attachment after deleting the source = %q, %v", data, err)
		}
		if c, err := e.svc.Discussion.ListComments(e.ctx, e.owner, dst, "requirement", req.ID); err != nil || len(c) != 2 {
			t.Errorf("comments after deleting the source = %d, %v", len(c), err)
		}
	})
}

func itoa(n int) string { return model.EntityIdentifier("", n)[1:] }

func (e *transferEnv) defectNumber(id string) int {
	e.t.Helper()
	d, err := e.st.Defect.GetByID(e.ctx, id)
	e.must(err)
	return d.SequenceNumber
}

// TestTransferIdentifiers covers the reserved number, old identifiers leading
// to the new place, who learns what, and the way back.
func TestTransferIdentifiers(t *testing.T) {
	dbtest.Each(t, func(t *testing.T, driver string, conn *sql.DB) {
		e := newTransferEnv(t, driver, conn)
		src, dst := e.product.ID, e.target.ID
		e.item(dst, "task", "Occupies number 1", "")
		first := e.item(src, "requirement", "First", "")
		id := e.defect("Broken")
		n := e.defectNumber(id)
		old := "DF-" + itoa(n)
		e.transfer(id, first.ID)
		if got := e.defectNumber(id); got != n {
			t.Errorf("free number %d changed to %d", n, got)
		}

		if next := e.defect("Next"); e.defectNumber(next) != n+1 {
			t.Errorf("the source assigned number %d again after %d left", e.defectNumber(next), n)
		}

		var moved *MovedError
		_, err := e.svc.Backlog.ResolveDefectRef(e.ctx, e.owner, src, old)
		if !errors.As(err, &moved) || !errors.Is(err, ErrNotFound) || moved.ProductID != dst || moved.ItemID != id || moved.Identifier != old {
			t.Errorf("old identifier: %v (%+v)", err, moved)
		}
		if _, err := e.svc.Backlog.ResolveDefectRef(e.ctx, e.owner, src, id); !errors.As(err, &moved) {
			t.Errorf("old ID: %v", err)
		}
		// dev has no access to the target: only that it moved.
		moved = nil
		_, err = e.svc.Backlog.ResolveDefectRef(e.ctx, e.dev, src, old)
		if !errors.As(err, &moved) || moved.ProductID != "" || moved.ProductName != "" || moved.Identifier != "" || err.Error() != old+" was moved to another product" {
			t.Errorf("without access: %v (%+v)", err, moved)
		}
		if got := e.svc.Backlog.Moved(e.ctx, e.mkOutsider(t), src, id); got != nil {
			t.Errorf("a stranger learns %+v", got)
		}

		// On to a third product and back: each place finds it, and the first
		// gives it its number back.
		third := e.newProduct("Third")
		_, err = e.svc.Transfer.Transfer(e.ctx, e.owner, TransferRequest{ProductID: dst, TargetID: third.ID, Items: []string{old}})
		e.must(err)
		for _, p := range []string{src, dst} {
			if got := e.svc.Backlog.Moved(e.ctx, e.owner, p, id); got == nil || got.ProductID != third.ID {
				t.Errorf("from %s it leads to %+v", p, got)
			}
		}
		back, err := e.svc.Transfer.Transfer(e.ctx, e.owner, TransferRequest{ProductID: third.ID, TargetID: src, Items: []string{id}})
		e.must(err)
		if back.Items[0].NewIdentifier != old {
			t.Errorf("came back as %s, was %s", back.Items[0].NewIdentifier, old)
		}
		if got, err := e.svc.Backlog.ResolveDefectRef(e.ctx, e.dev, src, old); err != nil || got != id {
			t.Errorf("back home: %q, %v", got, err)
		}
	})
}

// TestTransferPermissions checks both products item by item (SC-92), for
// tokens too (SC-52), and that a refused item stops the whole transfer.
func TestTransferPermissions(t *testing.T) {
	dbtest.Each(t, func(t *testing.T, driver string, conn *sql.DB) {
		e := newTransferEnv(t, driver, conn)
		src, dst := e.product.ID, e.target.ID
		id, task := e.defect("Broken"), e.item(src, "task", "Chore", "").ID
		owner := e.member(t, "own", model.RoleOwner)

		refused := func(u *model.User, ctx context.Context, items ...string) {
			t.Helper()
			if _, err := e.svc.Transfer.Transfer(ctx, u, e.request(items...)); !errors.Is(err, ErrForbidden) {
				t.Errorf("transfer of %v: %v, want forbidden", items, err)
			}
			if d, err := e.svc.Backlog.GetDefect(e.ctx, e.owner, src, id); err != nil || d.ProductID != src {
				t.Fatalf("the defect left: %v", err)
			}
		}
		_, err := e.svc.Transfer.Preview(e.ctx, owner, e.request(id))
		if !errors.Is(err, ErrForbidden) || strings.Contains(err.Error(), e.target.Name) {
			t.Errorf("target without access: %v", err)
		}
		if targets, err := e.svc.Transfer.Targets(e.ctx, owner, src, "defect"); err != nil || len(targets) != 0 {
			t.Errorf("targets = %v, %v", targets, err)
		}
		e.must(e.svc.Product.AddMember(e.ctx, e.owner, dst, owner.ID, model.RoleViewer))
		refused(owner, e.ctx, id)
		e.must(e.svc.Product.UpdateMember(e.ctx, e.owner, dst, owner.ID, model.RoleTester))
		refused(owner, e.ctx, id, task) // the task needs an owner there
		plan, err := e.svc.Transfer.Preview(e.ctx, owner, e.request(id, task))
		e.must(err)
		if len(plan.Items) != 1 || len(plan.Refused) != 1 || plan.Refused[0].Ref != task {
			t.Errorf("preview: %d items, refused %v", len(plan.Items), plan.Refused)
		}
		refused(e.dev, e.ctx, id)

		token := func(r access.Restriction) context.Context { return access.WithRestriction(e.ctx, &r) }
		write := access.Grants{access.Defects: access.Write, access.Backlog: access.Read}
		refused(owner, token(access.Restriction{Grants: write, ProductsRestricted: true, Products: []string{src}}), id)
		refused(owner, token(access.Restriction{Grants: access.Grants{access.Defects: access.Read, access.Backlog: access.Write}}), id)
		refused(e.owner, token(access.Restriction{Grants: write}), task)
		refused(owner, token(access.Restriction{Grants: write, RoleCap: model.RoleTester}), id)

		both := token(access.Restriction{Grants: write, ProductsRestricted: true, Products: []string{src, dst}})
		if _, err := e.svc.Transfer.Transfer(both, owner, e.request(id)); err != nil {
			t.Errorf("owner here, tester there: %v", err)
		}
		if _, err := e.svc.Transfer.Transfer(e.ctx, e.owner, e.request(id)); !errors.Is(err, ErrNotFound) {
			t.Errorf("transferring it again: %v", err)
		}
		if _, err := e.svc.Transfer.Transfer(e.ctx, e.owner, TransferRequest{ProductID: src, TargetID: src, Items: []string{task}}); !errors.Is(err, ErrTransferInvalid) {
			t.Errorf("into the same product: %v", err)
		}
	})
}

// TestTransferStatusAndCategory covers how status and category adapt.
func TestTransferStatusAndCategory(t *testing.T) {
	dbtest.Each(t, func(t *testing.T, driver string, conn *sql.DB) {
		e := newTransferEnv(t, driver, conn)
		src, dst := e.product.ID, e.target.ID

		// An item at work arrives waiting: in the first column not active.
		r := e.item(src, "requirement", "At work", "")
		e.setStatus(t, r.ID, "In Progress")
		if !e.reload(t, r.ID).IsActive {
			t.Skip("In Progress is no active column")
		}
		statuses, err := e.svc.Milestone.ListStatuses(e.ctx, e.owner, dst, "requirement")
		e.must(err)
		i := slices.IndexFunc(statuses, func(s *model.Status) bool { return !s.IsClosed && !s.IsActive })
		plan := e.transfer(r.ID)
		got, err := e.svc.Backlog.GetRequirement(e.ctx, e.owner, dst, r.ID)
		e.must(err)
		if got.IsActive || got.StatusID != statuses[i].ID || plan.Items[0].StatusTo != statuses[i].Name {
			t.Errorf("arrived active=%v in %s, want inactive in %s", got.IsActive, plan.Items[0].StatusTo, statuses[i].Name)
		}

		// A closed, archived item stays closed and archived, whatever the
		// target calls the status.
		done := e.item(src, "requirement", "Done", "")
		e.setStatus(t, done.ID, "Done")
		e.must(e.archive(e.owner, done.ID, true))
		for _, s := range statuses {
			if s.IsClosed {
				name := "Finished " + s.Name
				_, err := e.svc.Milestone.UpdateStatus(e.ctx, e.owner, dst, s.ID, UpdateStatusInput{Name: &name})
				e.must(err)
			}
		}
		plan = e.transfer(done.ID)
		got, err = e.svc.Backlog.GetRequirement(e.ctx, e.owner, dst, done.ID)
		e.must(err)
		if !got.Archived() || !strings.HasPrefix(plan.Items[0].StatusTo, "Finished ") {
			t.Errorf("archived=%v, status %s", got.Archived(), plan.Items[0].StatusTo)
		}

		// A category without a counterpart has to be chosen.
		own, err := e.svc.Category.CreateCategory(e.ctx, e.owner, CreateCategoryInput{ProductID: src, EntityType: "requirement", Name: "Wishes", Prefix: "WR", Position: 9})
		e.must(err)
		there, err := e.svc.Category.CreateCategory(e.ctx, e.owner, CreateCategoryInput{ProductID: dst, EntityType: "requirement", Name: "Services", Prefix: "QX", Position: 9})
		e.must(err)
		wish := func() *model.Requirement {
			t.Helper()
			w, err := e.svc.Backlog.CreateRequirement(e.ctx, e.owner, CreateRequirementInput{ProductID: src, CategoryID: own.ID, Title: "Wish"})
			e.must(err)
			return w
		}
		w := wish()
		p, err := e.svc.Transfer.Preview(e.ctx, e.owner, e.request(w.ID))
		e.must(err)
		if len(p.Missing) != 1 || p.Missing[0].ID != own.ID || p.Items[0].NewIdentifier != "" || len(p.TargetCategories) == 0 {
			t.Errorf("preview without a category: missing %v, as %q", p.Missing, p.Items[0].NewIdentifier)
		}
		if _, err := e.svc.Transfer.Transfer(e.ctx, e.owner, e.request(w.ID)); !errors.Is(err, ErrTransferInvalid) {
			t.Errorf("transfer without a category: %v", err)
		}
		for _, choice := range []string{"QX", "WR=qx", own.ID + "=" + there.ID} {
			item := wish()
			req := e.request(item.ID)
			req.Categories = []string{choice}
			p, err := e.svc.Transfer.Transfer(e.ctx, e.owner, req)
			if err != nil || !strings.HasPrefix(p.Items[0].NewIdentifier, "QX-") {
				t.Errorf("category %q: %v", choice, err)
			}
		}
		for _, choice := range []string{"XX", "XX=QX", "WR=XX"} {
			req := e.request(w.ID)
			req.Categories = []string{choice}
			if _, err := e.svc.Transfer.Preview(e.ctx, e.owner, req); !errors.Is(err, ErrTransferInvalid) {
				t.Errorf("category %q: %v", choice, err)
			}
		}
	})
}

// TestTransferredDefectOnResult keeps a failed result and its defect together
// across products: it is named, can stay on the result, and closing it in the
// other product sends the result to re-test (FR-123).
func TestTransferredDefectOnResult(t *testing.T) {
	dbtest.Each(t, func(t *testing.T, driver string, conn *sql.DB) {
		e := newTransferEnv(t, driver, conn)
		src, dst := e.product.ID, e.target.ID
		id := e.defect("Broken")
		e.must(e.fail(id))
		old := "DF-" + itoa(e.defectNumber(id))
		e.transfer(id)
		e.want("after the transfer", model.CampaignResultStatusFailed, id)

		n, err := e.svc.Backlog.NameDefect(e.ctx, e.owner, src, id)
		e.must(err)
		if !n.Moved || n.Identifier != old || n.Title != "Broken" {
			t.Errorf("named %+v", n)
		}
		n, err = e.svc.Backlog.NameDefect(e.ctx, e.dev, src, id)
		e.must(err)
		if n.Title != "" || n.Label() != old+" (moved to another product)" {
			t.Errorf("without access: %+v", n)
		}

		second := e.defect("Another")
		e.set(model.CampaignResultStatusFailed, id, second)
		e.want("with a second defect", model.CampaignResultStatusFailed, id, second)
		e.must(e.remove(second))
		if links, _ := e.st.Defect.ListLinks(e.ctx, id); len(links) != 0 {
			t.Errorf("links across products: %v", links)
		}
		// One that never was on the result cannot be named.
		foreign, err := e.svc.Backlog.CreateDefect(e.ctx, e.owner, CreateDefectInput{ProductID: dst, Title: "Foreign"})
		e.must(err)
		if _, err := e.svc.Testing.SetResultStatus(e.ctx, e.owner, src, e.campaign, e.result, model.CampaignResultStatusFailed, id, foreign.ID); !errors.Is(err, ErrNotFound) {
			t.Errorf("foreign defect: %v", err)
		}

		statuses, err := e.svc.Milestone.ListStatuses(e.ctx, e.owner, dst, "defect")
		e.must(err)
		closed := statuses[slices.IndexFunc(statuses, func(s *model.Status) bool { return s.IsClosed })]
		_, err = e.svc.Backlog.UpdateDefect(e.ctx, e.owner, dst, id, UpdateDefectInput{StatusID: &closed.ID})
		e.must(err)
		e.want("after closing it there", model.CampaignResultStatusRetest, id)
	})
}

// failingTransfers fails to move one defect.
type failingTransfers struct {
	store.TransferStore
	id string
}

func (f failingTransfers) MoveDefect(ctx context.Context, d *model.Defect) error {
	if d.ID == f.id {
		return errors.New("disk full")
	}
	return f.TransferStore.MoveDefect(ctx, d)
}

// TestTransferAllOrNothing fails half way and finds everything unchanged, the
// copied files included.
func TestTransferAllOrNothing(t *testing.T) {
	dbtest.Each(t, func(t *testing.T, driver string, conn *sql.DB) {
		e := newTransferEnv(t, driver, conn)
		src := e.product.ID
		id, second := e.defect("Broken"), e.defect("Broken too")
		att, err := e.svc.Discussion.CreateAttachment(e.ctx, e.owner, src, CreateAttachmentInput{
			OwnerType: "defect", OwnerID: id, Filename: "log.txt", ContentType: "text/plain", Content: strings.NewReader("boom")})
		e.must(err)
		e.svc.Transfer.st.Transfer = failingTransfers{e.st.Transfer, second}

		if _, err := e.svc.Transfer.Transfer(e.ctx, e.owner, e.request(id, second)); err == nil {
			t.Fatal("the transfer succeeded")
		}
		for _, d := range []string{id, second} {
			if got, err := e.svc.Backlog.GetDefect(e.ctx, e.owner, src, d); err != nil || got.ProductID != src {
				t.Errorf("defect after the failure: %v", err)
			}
		}
		_, content, err := e.svc.Discussion.OpenAttachment(e.ctx, e.owner, src, att.ID)
		e.must(err)
		data, _ := io.ReadAll(content)
		_ = content.Close()
		if string(data) != "boom" {
			t.Errorf("attachment = %q", data)
		}
		if _, err := e.svc.Transfer.blobs.Open(e.ctx, strings.Replace(att.StoragePath, src, e.target.ID, 1)); err == nil {
			t.Error("the copied file was left behind")
		}
	})
}
