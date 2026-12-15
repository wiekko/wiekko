// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"wiekko.net/internal/cli/ops"
	"wiekko.net/internal/cli/output"
	"wiekko.net/internal/cli/render"
)

// Manual test cases and testing campaigns (DF-8). Campaign names may contain
// spaces: commands take the name as their (unquoted) arguments, like
// capability names.

func emitCampaign(a *app, d *ops.CampaignDetail) error {
	return a.emit(d, func(w io.Writer, _ output.Format) error { return render.CampaignDetail(w, d) })
}

// campaignName joins a command's arguments into a campaign name.
func campaignName(args []string) string { return strings.TrimSpace(strings.Join(args, " ")) }

// --- Test cases ---

func testCreateCommand() *command {
	var in ops.NewTestCase
	var automatic bool
	var desc textFlags
	return &command{
		name:    "test create",
		summary: "create a test case, manual unless --automatic (developer role)",
		flags: func(fs *flag.FlagSet) {
			fs.StringVar(&in.Title, "title", "", "title (required)")
			desc.bind(fs, "body", "Markdown description: preconditions, steps, expected results")
			fs.BoolVar(&automatic, "automatic", false, "an automatic test, matched to test runs by --test-id")
			fs.StringVar(&in.TestIdentifier, "test-id", "", "test identifier of an automatic test, e.g. example.com/app.TestAdd")
			fs.StringVar(&in.Capability, "capability", "", "capability the test case belongs to")
			fs.StringVar(&in.Component, "component", "", "component the test case belongs to")
			fs.StringVar(&in.PyramidLevel, "pyramid-level", "", "pyramid level, e.g. e2e")
			fs.StringVar(&in.Requirement, "req", "", "requirement the test case verifies, e.g. FR-12")
			fs.Var((*listFlag)(&in.Constraints), "constraint", "constraint the test case verifies (repeatable or comma-separated)")
			fs.Var((*listFlag)(&in.Environments), "env", "runtime environment to run it in (repeatable or comma-separated)")
		},
		run: func(ctx context.Context, a *app, args []string) error {
			if err := noArgs("test create", args); err != nil {
				return err
			}
			if strings.TrimSpace(in.Title) == "" {
				return usageErr(errors.New("--title is required"))
			}
			if automatic {
				in.Mode = "automatic"
			}
			var err error
			if in.Description, err = desc.value(a, "body"); err != nil {
				return err
			}
			s, err := a.session()
			if err != nil {
				return err
			}
			d, err := s.CreateTestCase(ctx, in)
			if err != nil {
				return usageIfInput(err)
			}
			return a.emit(d, func(w io.Writer, _ output.Format) error { return render.TestCase(w, d) })
		},
	}
}

func testDeleteCommand() *command {
	var yes bool
	return &command{
		name:    "test delete",
		args:    "<test identifier|short ID>",
		summary: "delete a test case; campaigns keep its results (developer role)",
		flags:   func(fs *flag.FlagSet) { fs.BoolVar(&yes, "yes", false, "confirm the deletion") },
		run: func(ctx context.Context, a *app, args []string) error {
			ref, err := oneArg("test delete", "<test identifier|short ID> --yes", args)
			if err != nil {
				return err
			}
			if err := confirmDelete("a test case", yes); err != nil {
				return err
			}
			s, err := a.session()
			if err != nil {
				return err
			}
			r, err := s.DeleteTestCase(ctx, ref)
			if err != nil {
				return usageIfInput(err)
			}
			return emitDeleted(a, "test case "+r.Identifier, r)
		},
	}
}

// --- Campaigns ---

func campaignListCommand() *command {
	return &command{
		name:    "campaign list",
		summary: "list testing campaigns: active, drafts, closed",
		run: func(ctx context.Context, a *app, args []string) error {
			if err := noArgs("campaign list", args); err != nil {
				return err
			}
			s, err := a.session()
			if err != nil {
				return err
			}
			items, err := s.ListCampaigns(ctx)
			if err != nil {
				return err
			}
			return a.emit(items, func(w io.Writer, f output.Format) error { return render.Campaigns(w, f, items) })
		},
	}
}

func campaignShowCommand() *command {
	return &command{
		name:    "campaign show",
		args:    "[name|ID]",
		summary: "show a campaign (default: the active one) with every result",
		run: func(ctx context.Context, a *app, args []string) error {
			s, err := a.session()
			if err != nil {
				return err
			}
			d, err := s.ShowCampaign(ctx, campaignName(args))
			if err != nil {
				return usageIfInput(err)
			}
			return emitCampaign(a, d)
		},
	}
}

func campaignCreateCommand() *command {
	var in ops.NewCampaign
	var desc textFlags
	return &command{
		name:    "campaign create",
		summary: "create a draft campaign with the test cases to run (owner role)",
		flags: func(fs *flag.FlagSet) {
			fs.StringVar(&in.Name, "name", "", "campaign name (required)")
			desc.bind(fs, "body", "Markdown description")
			fs.StringVar(&in.StartsAt, "starts", "", "planned start date, e.g. 2026-12-01")
			fs.StringVar(&in.EndsAt, "ends", "", "planned end date")
			fs.Var((*listFlag)(&in.TestCases), "test", "test case to run: test identifier or short ID (repeatable or comma-separated; at least one)")
		},
		run: func(ctx context.Context, a *app, args []string) error {
			if err := noArgs("campaign create", args); err != nil {
				return err
			}
			if strings.TrimSpace(in.Name) == "" {
				return usageErr(errors.New("--name is required"))
			}
			if len(in.TestCases) == 0 {
				return usageErr(errors.New("give at least one --test"))
			}
			var err error
			if in.Description, err = desc.value(a, "body"); err != nil {
				return err
			}
			s, err := a.session()
			if err != nil {
				return err
			}
			d, err := s.CreateCampaign(ctx, in)
			if err != nil {
				return usageIfInput(err)
			}
			return emitCampaign(a, d)
		},
	}
}

func campaignUpdateCommand() *command {
	var name, starts, ends string
	var desc textFlags
	var set flagsSet
	return &command{
		name:    "campaign update",
		args:    "<name|ID>",
		summary: "change a campaign's name, description or dates (owner role)",
		flags: func(fs *flag.FlagSet) {
			set.bind(fs)
			fs.StringVar(&name, "name", "", "new name")
			desc.bind(fs, "body", "new Markdown description, replacing the whole text (empty clears it)")
			fs.StringVar(&starts, "starts", "", `new start date, e.g. 2026-12-01; "" clears it`)
			fs.StringVar(&ends, "ends", "", `new end date; "" clears it`)
		},
		run: func(ctx context.Context, a *app, args []string) error {
			ref := campaignName(args)
			if ref == "" {
				return usageErr(errors.New("usage: wiekko campaign update <name|ID> [--name …] [--body …] [--starts …] [--ends …]"))
			}
			in := ops.CampaignChange{Campaign: ref, Name: set.optional("name", name),
				StartsAt: set.optional("starts", starts), EndsAt: set.optional("ends", ends)}
			var err error
			if in.Description, err = set.optionalText(a, &desc, "body"); err != nil {
				return err
			}
			if in.Name == nil && in.Description == nil && in.StartsAt == nil && in.EndsAt == nil {
				return usageErr(errors.New("nothing to change: give --name, --body, --starts or --ends"))
			}
			s, err := a.session()
			if err != nil {
				return err
			}
			d, err := s.UpdateCampaign(ctx, in)
			if err != nil {
				return usageIfInput(err)
			}
			return emitCampaign(a, d)
		},
	}
}

// campaignScopeCommand adds test cases to a draft campaign or removes them.
func campaignScopeCommand(remove bool) *command {
	var in ops.CampaignScope
	verb, summary := "add", "add test cases to a draft campaign (owner role)"
	if remove {
		verb, summary = "remove", "take test cases out of a draft campaign (owner role)"
	}
	name := "campaign " + verb
	return &command{
		name:    name,
		args:    "<name|ID>",
		summary: summary,
		flags: func(fs *flag.FlagSet) {
			fs.Var((*listFlag)(&in.TestCases), "test", "test case: test identifier or short ID (repeatable or comma-separated)")
		},
		run: func(ctx context.Context, a *app, args []string) error {
			in.Campaign, in.Remove = campaignName(args), remove
			if in.Campaign == "" || len(in.TestCases) == 0 {
				return usageErr(fmt.Errorf("usage: wiekko %s <name|ID> --test <test>…", name))
			}
			s, err := a.session()
			if err != nil {
				return err
			}
			d, err := s.ChangeCampaignScope(ctx, in)
			if err != nil {
				return usageIfInput(err)
			}
			return emitCampaign(a, d)
		},
	}
}

func campaignActivateCommand() *command {
	return &command{
		name:    "campaign activate",
		args:    "<name|ID>",
		summary: "start a draft campaign; only one can be active (owner role)",
		run: func(ctx context.Context, a *app, args []string) error {
			ref := campaignName(args)
			if ref == "" {
				return usageErr(errors.New("usage: wiekko campaign activate <name|ID>"))
			}
			s, err := a.session()
			if err != nil {
				return err
			}
			d, err := s.ActivateCampaign(ctx, ops.CampaignRef{Campaign: ref})
			if err != nil {
				return usageIfInput(err)
			}
			return emitCampaign(a, d)
		},
	}
}

func campaignCloseCommand() *command {
	var force bool
	return &command{
		name:    "campaign close",
		args:    "[name|ID]",
		summary: "close a campaign (default: the active one), freezing its results (owner role)",
		flags: func(fs *flag.FlagSet) {
			fs.BoolVar(&force, "force", false, "close it even though results are still pending, blocked or awaiting a retest")
		},
		run: func(ctx context.Context, a *app, args []string) error {
			s, err := a.session()
			if err != nil {
				return err
			}
			d, err := s.CloseCampaign(ctx, ops.CampaignClose{Campaign: campaignName(args), Force: force})
			if err != nil {
				return usageIfInput(err)
			}
			return emitCampaign(a, d)
		},
	}
}

func campaignDeleteCommand() *command {
	var yes bool
	return &command{
		name:    "campaign delete",
		args:    "<name|ID>",
		summary: "delete a campaign with its results (owner role)",
		flags:   func(fs *flag.FlagSet) { fs.BoolVar(&yes, "yes", false, "confirm the deletion") },
		run: func(ctx context.Context, a *app, args []string) error {
			ref := campaignName(args)
			if ref == "" {
				return usageErr(errors.New("usage: wiekko campaign delete <name|ID> --yes"))
			}
			if err := confirmDelete("a campaign", yes); err != nil {
				return err
			}
			s, err := a.session()
			if err != nil {
				return err
			}
			r, err := s.DeleteCampaign(ctx, ref)
			if err != nil {
				return usageIfInput(err)
			}
			return emitDeleted(a, "campaign", r)
		},
	}
}

func campaignResultCommand() *command {
	var in ops.ResultChange
	return &command{
		name:    "campaign result",
		args:    "<test identifier|short ID> <status>",
		summary: "record a test result in a campaign: passed, failed (needs --defect), blocked, skipped, retest or pending (tester role)",
		flags: func(fs *flag.FlagSet) {
			fs.StringVar(&in.Campaign, "campaign", "", "campaign name or ID (default: the active one)")
			fs.StringVar(&in.Environment, "env", "", "runtime environment, when the test case runs in several")
			fs.Var((*listFlag)(&in.Defects), "defect", "defect the failure shows, e.g. DF-17 (repeatable or comma-separated; failed needs at least one); replaces those on the result")
		},
		run: func(ctx context.Context, a *app, args []string) error {
			if len(args) != 2 {
				return usageErr(errors.New("usage: wiekko campaign result <test> <status> [--campaign …] [--env …] [--defect DF-17]"))
			}
			in.TestCase, in.Status = args[0], args[1]
			s, err := a.session()
			if err != nil {
				return err
			}
			d, err := s.RecordResult(ctx, in)
			if err != nil {
				return usageIfInput(err)
			}
			return emitCampaign(a, d)
		},
	}
}
