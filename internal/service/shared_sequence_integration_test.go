// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package service

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/google/uuid"

	"wiekko.net/internal/database/dbtest"
	"wiekko.net/internal/model"
)

// TestDefectsShareTheBacklogSequence covers FR-176: new requirements, tasks
// and defects of a product draw from one sequence, above every number in use.
// Items from before that keep their identifiers, also where a defect has the
// number of a requirement.
func TestDefectsShareTheBacklogSequence(t *testing.T) {
	dbtest.Each(t, func(t *testing.T, driver string, conn *sql.DB) {
		e := newActivationEnv(t, driver, conn)
		ctx := context.Background()
		create := func(productID, kind string) int {
			t.Helper()
			if kind == "defect" {
				d, err := e.svc.Backlog.CreateDefect(ctx, e.owner, CreateDefectInput{ProductID: productID, Title: "Broken"})
				if err != nil {
					t.Fatal(err)
				}
				return d.SequenceNumber
			}
			r, err := e.svc.Backlog.CreateRequirement(ctx, e.owner, CreateRequirementInput{ProductID: productID, Kind: kind, Title: "Item"})
			if err != nil {
				t.Fatal(err)
			}
			return r.SequenceNumber
		}
		want := func(productID string, first int, kinds ...string) {
			t.Helper()
			for i, kind := range kinds {
				if n := create(productID, kind); n != first+i {
					t.Errorf("new %s got number %d, want %d", kind, n, first+i)
				}
			}
		}

		req := e.requirement(t)
		if req.SequenceNumber != 1 {
			t.Fatalf("first requirement has number %d", req.SequenceNumber)
		}

		// Defects numbered by their former own counter: one shares the
		// requirement's number, one is ahead of the backlog.
		now := time.Now().UTC().Format(time.RFC3339)
		old := map[int]string{}
		for _, seq := range []int{1, 5} {
			d := &model.Defect{ID: uuid.NewString(), ProductID: e.product.ID, SequenceNumber: seq, Title: "Old",
				Criticality: model.DefectCriticalityLow, CreatedAt: now, UpdatedAt: now}
			if err := e.st.Defect.Create(ctx, d); err != nil {
				t.Fatal(err)
			}
			old[seq] = d.ID
		}

		want(e.product.ID, 6, "requirement", "defect", "task", "defect", "requirement")

		for ref, id := range map[string]string{"DF-1": old[1], "DF-5": old[5]} {
			if got, err := e.svc.Backlog.ResolveDefectRef(ctx, e.owner, e.product.ID, ref); err != nil || got != id {
				t.Errorf("%s resolves to %q, %v; want %q", ref, got, err, id)
			}
		}
		if got, err := e.svc.Backlog.ResolveRequirementRef(ctx, e.owner, e.product.ID, "FR-1"); err != nil || got != req.ID {
			t.Errorf("FR-1 resolves to %q, %v; want %q", got, err, req.ID)
		}

		// Constraints keep a counter of their own, and so does each product.
		cats, err := e.st.Category.ListByProductID(ctx, e.product.ID, "constraint")
		if err != nil || len(cats) == 0 {
			t.Fatalf("constraint categories = %v, %v", cats, err)
		}
		con, err := e.svc.Constraint.CreateConstraint(ctx, e.owner, CreateConstraintInput{ProductID: e.product.ID, CategoryID: cats[0].ID, Title: "Rule"})
		if err != nil || con.SequenceNumber != 1 {
			t.Errorf("first constraint = %+v, %v; want number 1", con, err)
		}
		other, err := e.svc.Product.Create(ctx, e.owner, CreateProductInput{Name: "Other"})
		if err != nil {
			t.Fatal(err)
		}
		want(other.ID, 1, "defect", "requirement")
	})
}
