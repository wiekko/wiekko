// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package service

import (
	"context"
	"database/sql"
	"slices"
	"sync"
	"testing"

	"wiekko.net/internal/database/dbtest"
	"wiekko.net/internal/model"
)

// resultDefectsEnv is an active campaign with one pending result.
type resultDefectsEnv struct {
	*activationEnv
	t        *testing.T
	campaign string
	result   string
	testCase string
}

func newResultDefectsEnv(t *testing.T, driver string, conn *sql.DB) *resultDefectsEnv {
	t.Helper()
	ctx := context.Background()
	e := &resultDefectsEnv{activationEnv: newActivationEnv(t, driver, conn), t: t}
	tc, err := e.svc.Testing.CreateTestCase(ctx, e.owner, CreateTestCaseInput{ProductID: e.product.ID, Title: "Login works", ExecutionMode: "manual"})
	if err != nil {
		t.Fatal(err)
	}
	c, err := e.svc.Testing.CreateCampaign(ctx, e.owner, CreateCampaignInput{ProductID: e.product.ID, Name: "Release", TestCaseIDs: []string{tc.ID}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Testing.ActivateCampaign(ctx, e.owner, e.product.ID, c.ID); err != nil {
		t.Fatal(err)
	}
	results, err := e.svc.Testing.ListCampaignResults(ctx, e.owner, e.product.ID, c.ID)
	if err != nil || len(results) != 1 {
		t.Fatalf("results = %v, %v", results, err)
	}
	e.campaign, e.result, e.testCase = c.ID, results[0].ID, tc.ID
	return e
}

func (e *resultDefectsEnv) defect(title string) string {
	e.t.Helper()
	d, err := e.svc.Backlog.CreateDefect(context.Background(), e.owner, CreateDefectInput{ProductID: e.product.ID, Title: title})
	if err != nil {
		e.t.Fatal(err)
	}
	return d.ID
}

func (e *resultDefectsEnv) fail(defectID string) error {
	_, err := e.svc.Testing.FailResult(context.Background(), e.owner, e.product.ID, e.campaign, e.result, defectID)
	return err
}

func (e *resultDefectsEnv) remove(defectID string) error {
	_, err := e.svc.Testing.RemoveResultDefect(context.Background(), e.owner, e.product.ID, e.campaign, e.result, defectID)
	return err
}

func (e *resultDefectsEnv) set(status string, defectIDs ...string) {
	e.t.Helper()
	if _, err := e.svc.Testing.SetResultStatus(context.Background(), e.owner, e.product.ID, e.campaign, e.result, status, defectIDs...); err != nil {
		e.t.Fatal(err)
	}
}

func (e *resultDefectsEnv) closeDefect(id string) error {
	_, err := e.svc.Backlog.UpdateDefect(context.Background(), e.owner, e.product.ID, id, UpdateDefectInput{StatusID: e.status("defect", "Done")})
	return err
}

// want checks the stored result.
func (e *resultDefectsEnv) want(what, status string, defectIDs ...string) {
	e.t.Helper()
	r, err := e.st.CampaignResult.GetByID(context.Background(), e.result)
	if err != nil {
		e.t.Fatal(err)
	}
	if r.Status != status || !slices.Equal(r.DefectIDs, defectIDs) {
		e.t.Fatalf("%s: result is %s with %v, want %s with %v", what, r.Status, r.DefectIDs, status, defectIDs)
	}
}

func (e *resultDefectsEnv) must(err error) {
	e.t.Helper()
	if err != nil {
		e.t.Fatal(err)
	}
}

// TestResultWithSeveralDefects covers FR-173: adding and removing defects on a
// failed result, their links to the test case, and the history.
func TestResultWithSeveralDefects(t *testing.T) {
	dbtest.Each(t, func(t *testing.T, driver string, conn *sql.DB) {
		e := newResultDefectsEnv(t, driver, conn)
		ctx := context.Background()
		a, b, c := e.defect("Cookie lost"), e.defect("Wrong redirect"), e.defect("Unrelated")

		if err := e.remove(a); err == nil {
			t.Error("removed a defect from a pending result")
		}
		e.must(e.fail(a))
		e.must(e.fail(b))
		e.want("after adding a second defect", model.CampaignResultStatusFailed, a, b)
		e.must(e.fail(b)) // already on the result: nothing to record

		linked, _, err := e.svc.Backlog.ListLinkedDefects(ctx, e.owner, e.product.ID, model.DefectLinkTargetTestCase, e.testCase)
		if err != nil || len(linked) != 2 {
			t.Errorf("test case has %d defects, %v; want both", len(linked), err)
		}

		if err := e.remove(c); err == nil {
			t.Error("removed a defect that is not on the result")
		}
		e.must(e.remove(a))
		e.want("after removing the first defect", model.CampaignResultStatusFailed, b)
		if err := e.remove(b); err == nil {
			t.Error("removed the last defect of a failed result")
		}
		e.want("after trying to remove the last defect", model.CampaignResultStatusFailed, b)
		e.set(model.CampaignResultStatusPassed)
		e.want("after passing", model.CampaignResultStatusPassed)

		events, err := e.svc.Testing.ListEventsForResult(ctx, e.owner, e.product.ID, e.campaign, e.result)
		if err != nil {
			t.Fatal(err)
		}
		// Events within one second have no defined order.
		type change struct{ from, to, added, removed string }
		got := map[change]int{}
		one := func(ids []string) string {
			switch {
			case len(ids) == 0:
				return ""
			case len(ids) == 1:
				return ids[0]
			}
			return "several"
		}
		for _, ev := range events {
			got[change{ev.FromStatus, ev.ToStatus, one(ev.AddedDefectIDs), one(ev.RemovedDefectIDs)}]++
		}
		want := []change{
			{"pending", "failed", a, ""},
			{"failed", "failed", b, ""},
			{"failed", "failed", "", a},
			{"failed", "passed", "", b},
		}
		for _, w := range want {
			if got[w] != 1 {
				t.Errorf("history has %+v %d times, want once", w, got[w])
			}
		}
		if len(events) != len(want) {
			t.Errorf("%d events, want %d", len(events), len(want))
		}
		// Only verdicts count as changes of the result.
		churn, err := e.svc.Testing.ResultChurn(ctx, e.owner, e.product.ID, e.campaign)
		if err != nil || churn[e.result] != 2 {
			t.Errorf("churn = %v, %v; want 2 verdicts", churn, err)
		}

		// A new failure starts over; a list replaces what is on record.
		e.must(e.fail(c))
		e.want("after failing again", model.CampaignResultStatusFailed, c)
		e.set(model.CampaignResultStatusFailed, b, a, b)
		e.want("after setting the list", model.CampaignResultStatusFailed, b, a)
	})
}

// TestRetestWaitsForAllDefects covers FR-123 with several defects (FR-173).
func TestRetestWaitsForAllDefects(t *testing.T) {
	dbtest.Each(t, func(t *testing.T, driver string, conn *sql.DB) {
		e := newResultDefectsEnv(t, driver, conn)
		a, b := e.defect("Cookie lost"), e.defect("Wrong redirect")
		e.set(model.CampaignResultStatusFailed, a, b)
		e.must(e.closeDefect(a))
		e.want("with one of two defects closed", model.CampaignResultStatusFailed, a, b)
		e.must(e.closeDefect(b))
		e.want("with both defects closed", model.CampaignResultStatusRetest, a, b)

		// Taking the last open defect off leaves nothing to wait for.
		c, d := e.defect("Third"), e.defect("Filed by mistake")
		e.set(model.CampaignResultStatusFailed, c, d)
		e.must(e.closeDefect(c))
		e.want("with the mistaken defect open", model.CampaignResultStatusFailed, c, d)
		e.must(e.remove(d))
		e.want("after removing the last open defect", model.CampaignResultStatusRetest, c)
	})
}

// Defects closed at the same time must see each other, or the result would
// stay failed with nothing left to reopen it.
func TestDefectsClosedConcurrentlyReachRetest(t *testing.T) {
	dbtest.Each(t, func(t *testing.T, driver string, conn *sql.DB) {
		e := newResultDefectsEnv(t, driver, conn)
		for range 5 {
			ids := []string{e.defect("One"), e.defect("Two"), e.defect("Three")}
			e.set(model.CampaignResultStatusFailed, ids...)
			var wg sync.WaitGroup
			errs := make([]error, len(ids))
			for i, id := range ids {
				wg.Add(1)
				go func() {
					defer wg.Done()
					errs[i] = e.closeDefect(id)
				}()
			}
			wg.Wait()
			for _, err := range errs {
				e.must(err)
			}
			e.want("after closing all defects at once", model.CampaignResultStatusRetest, ids...)
		}
	})
}
