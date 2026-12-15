// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package mcp

import (
	"context"
	"io"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"wiekko.net/internal/cli/ops"
	"wiekko.net/internal/cli/output"
	"wiekko.net/internal/cli/render"
)

// Manual test cases and testing campaigns (DF-8). As everywhere in this
// server, nothing here deletes: removing test cases from a campaign and
// deleting test cases or campaigns are CLI only.

func registerCampaignReadTools(s *sdk.Server, h *handlers) {
	readTool(s, h, "list_campaigns", "List testing campaigns",
		"All testing campaigns, active first, then drafts, then closed ones, with verdict and result counts.",
		func(ctx context.Context, sess *ops.Session, _ struct{}) (Items[ops.CampaignView], func(io.Writer) error, error) {
			v, err := sess.ListCampaigns(ctx)
			return Items[ops.CampaignView]{v}, func(w io.Writer) error { return render.Campaigns(w, output.Markdown, v) }, err
		})
	readTool(s, h, "get_campaign", "Show a testing campaign",
		"One testing campaign (the active one if ref is omitted) with its description and every result: "+
			"test case, environment, status and linked defect. Use it to see which results are still pending.",
		func(ctx context.Context, sess *ops.Session, in CampaignInput) (*ops.CampaignDetail, func(io.Writer) error, error) {
			v, err := sess.ShowCampaign(ctx, in.Ref)
			return v, func(w io.Writer) error { return render.CampaignDetail(w, v) }, err
		})
}

func registerCampaignWriteTools(s *sdk.Server, h *handlers) {
	writeTool(s, h, "create_test_case", "Create a test case",
		"Create a test case, manual by default: title, steps in the description, and optionally the requirement and constraints it verifies, "+
			"its capability, component, pyramid level and the runtime environments it runs in. "+
			"Automatic tests are better created from a test run with sync_test_cases. Requires the developer role. Returns the new test case.",
		false,
		func(ctx context.Context, sess *ops.Session, in ops.NewTestCase) (*ops.TestCaseDetail, func(io.Writer) error, error) {
			v, err := sess.CreateTestCase(ctx, in)
			return v, func(w io.Writer) error { return render.TestCase(w, v) }, err
		})
	writeTool(s, h, "update_test_case", "Update a test case",
		"Change a test case's title or description (each replaces the whole text); omitted fields stay. "+
			"Links are changed with link_test_case. Requires the developer role. Returns the updated test case.",
		true,
		func(ctx context.Context, sess *ops.Session, in ops.TestCaseChange) (*ops.TestCaseDetail, func(io.Writer) error, error) {
			v, err := sess.UpdateTestCase(ctx, in)
			return v, func(w io.Writer) error { return render.TestCase(w, v) }, err
		})
	writeTool(s, h, "create_campaign", "Create a testing campaign",
		"Create a draft testing campaign with the test cases to run; it gets one pending result per test case and environment. "+
			"Requires the product owner role. Returns the campaign with its results.",
		false,
		func(ctx context.Context, sess *ops.Session, in ops.NewCampaign) (*ops.CampaignDetail, func(io.Writer) error, error) {
			v, err := sess.CreateCampaign(ctx, in)
			return v, func(w io.Writer) error { return render.CampaignDetail(w, v) }, err
		})
	writeTool(s, h, "update_campaign", "Update a testing campaign",
		"Change a campaign's name, description or planned dates; omitted fields stay. A closed campaign cannot be changed. "+
			"Requires the product owner role.",
		true,
		func(ctx context.Context, sess *ops.Session, in ops.CampaignChange) (*ops.CampaignDetail, func(io.Writer) error, error) {
			v, err := sess.UpdateCampaign(ctx, in)
			return v, func(w io.Writer) error { return render.CampaignDetail(w, v) }, err
		})
	writeTool(s, h, "add_campaign_test_cases", "Add test cases to a campaign",
		"Add test cases to a draft campaign; ones already in it are left as they are. Requires the product owner role.",
		true,
		func(ctx context.Context, sess *ops.Session, in ops.CampaignScope) (*ops.CampaignDetail, func(io.Writer) error, error) {
			v, err := sess.ChangeCampaignScope(ctx, in)
			return v, func(w io.Writer) error { return render.CampaignDetail(w, v) }, err
		})
	writeTool(s, h, "activate_campaign", "Activate a testing campaign",
		"Start a draft campaign so results can be recorded. Only one campaign can be active at a time. Requires the product owner role.",
		true,
		func(ctx context.Context, sess *ops.Session, in ops.CampaignRef) (*ops.CampaignDetail, func(io.Writer) error, error) {
			v, err := sess.ActivateCampaign(ctx, in)
			return v, func(w io.Writer) error { return render.CampaignDetail(w, v) }, err
		})
	writeTool(s, h, "record_test_result", "Record a test result",
		"Record the outcome of running a test case in a campaign (the active one if campaign is omitted): passed, failed, blocked, skipped, retest or pending. "+
			"A failed result needs the defects it shows, at least one; check list_defects and report a new one with create_defect first. They replace the defects already on the result. "+
			"Name the environment when the test case runs in several. Requires the tester role. Returns the campaign.",
		true,
		func(ctx context.Context, sess *ops.Session, in ops.ResultChange) (*ops.CampaignDetail, func(io.Writer) error, error) {
			v, err := sess.RecordResult(ctx, in)
			return v, func(w io.Writer) error { return render.CampaignDetail(w, v) }, err
		})
	writeTool(s, h, "close_campaign", "Close a testing campaign",
		"Close the active (or named) campaign, freezing its results. While results are still pending, blocked or awaiting a retest "+
			"this is refused unless force is true; ask the user before forcing. Requires the product owner role.",
		true,
		func(ctx context.Context, sess *ops.Session, in ops.CampaignClose) (*ops.CampaignDetail, func(io.Writer) error, error) {
			v, err := sess.CloseCampaign(ctx, in)
			return v, func(w io.Writer) error { return render.CampaignDetail(w, v) }, err
		})
}
