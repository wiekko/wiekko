// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package controller

import (
	"testing"

	"wiekko.net/internal/model"
)

// TestVerificationEndsWhenDefectIsRemoved covers FR-173: once a tester takes a
// defect off a failed result, a later pass does not verify that defect.
func TestVerificationEndsWhenDefectIsRemoved(t *testing.T) {
	ev := func(from, to string, on, removed []string) *model.CampaignResultEvent {
		return &model.CampaignResultEvent{FromStatus: from, ToStatus: to, DefectIDs: on, RemovedDefectIDs: removed}
	}
	failed := ev("pending", "failed", []string{"a", "b"}, nil)
	removed := ev("failed", "failed", []string{"b"}, []string{"a"})
	passed := ev("failed", "passed", nil, []string{"b"})
	for _, tc := range []struct {
		name   string
		events []*model.CampaignResultEvent
		want   int
	}{
		{"removed, then passed", []*model.CampaignResultEvent{failed, removed, passed}, 2},
		{"removed and put back", []*model.CampaignResultEvent{failed, removed, ev("failed", "failed", []string{"b", "a"}, nil), ev("failed", "passed", nil, []string{"b", "a"})}, 4},
		{"cleared by the pass", []*model.CampaignResultEvent{failed, ev("failed", "passed", nil, []string{"a", "b"})}, 2},
		{"passed, then failed for another reason", []*model.CampaignResultEvent{failed, ev("failed", "retest", []string{"a", "b"}, nil), ev("retest", "failed", []string{"c"}, []string{"a", "b"}), passed}, 4},
	} {
		if got := len(untilDefectRemoved(tc.events, "a")); got != tc.want {
			t.Errorf("%s: %d events, want %d", tc.name, got, tc.want)
		}
	}
}
