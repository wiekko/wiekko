// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package ops

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"wiekko.net/internal/client"
)

// Manual test cases and testing campaigns (DF-8): what the web interface
// does with them, from the CLI and MCP. As everywhere, names are resolved and
// input is checked before the first write, and the server decides who may do
// what.

// NewTestCase creates a test case, by default a manual one.
type NewTestCase struct {
	Title          string   `json:"title" jsonschema:"short title: what the test checks"`
	Description    string   `json:"description,omitempty" jsonschema:"Markdown description: preconditions, steps and expected results"`
	Mode           string   `json:"mode,omitempty" jsonschema:"manual (default) or automatic"`
	TestIdentifier string   `json:"test_identifier,omitempty" jsonschema:"for automatic tests: the identifier test runs report, e.g. example.com/app.TestAdd"`
	Capability     string   `json:"capability,omitempty" jsonschema:"capability (name or ID) the test case belongs to"`
	Component      string   `json:"component,omitempty" jsonschema:"component (name or ID) the test case belongs to"`
	PyramidLevel   string   `json:"pyramid_level,omitempty" jsonschema:"pyramid level (name or ID), e.g. e2e"`
	Requirement    string   `json:"requirement,omitempty" jsonschema:"requirement the test case verifies, e.g. FR-12"`
	Constraints    []string `json:"constraints,omitempty" jsonschema:"constraints the test case verifies, e.g. SC-30"`
	Environments   []string `json:"environments,omitempty" jsonschema:"runtime environments (name or ID) to run it in; a campaign gets one result per environment"`
}

// CreateTestCase creates a test case and links it (developer role).
func (s *Session) CreateTestCase(ctx context.Context, in NewTestCase) (*TestCaseDetail, error) {
	title, err := newTitle(&in.Title)
	if err != nil {
		return nil, errors.New("a title is required")
	}
	mode := strings.ToLower(strings.TrimSpace(in.Mode))
	if mode == "" {
		mode = "manual"
	}
	if mode != "manual" && mode != "automatic" {
		return nil, fmt.Errorf("mode must be manual or automatic, not %q", in.Mode)
	}
	body := client.TestCaseCreate{Title: *title, Description: in.Description, ExecutionMode: mode,
		TestIdentifier: strings.TrimSpace(in.TestIdentifier)}
	if in.Capability != "" {
		c, err := s.findCapability(ctx, in.Capability)
		if err != nil {
			return nil, err
		}
		body.CapabilityID = c.ID
	}
	if in.Component != "" {
		c, err := s.findComponent(ctx, in.Component)
		if err != nil {
			return nil, err
		}
		body.ComponentID = c.ID
	}
	if in.PyramidLevel != "" {
		if body.PyramidLevelID, err = s.pyramidLevelID(ctx, in.PyramidLevel); err != nil {
			return nil, err
		}
	}
	reqID := ""
	if in.Requirement != "" {
		r, err := s.requirement(ctx, in.Requirement, "requirement")
		if err != nil {
			return nil, err
		}
		reqID = r.ID
	}
	constraintIDs, err := s.constraintIDs(ctx, in.Constraints)
	if err != nil {
		return nil, err
	}
	envIDs, err := s.environmentIDs(ctx, in.Environments)
	if err != nil {
		return nil, err
	}

	tc, err := s.C.CreateTestCase(ctx, s.ProductID, body)
	if err != nil {
		return nil, err
	}
	linkErr := func(err error) error {
		return fmt.Errorf("test case %s was created, but linking it failed: %w", ShortID(tc.ID), err)
	}
	if reqID != "" {
		if err := s.C.LinkTestCaseRequirement(ctx, s.ProductID, tc.ID, reqID); err != nil {
			return nil, linkErr(err)
		}
	}
	for _, id := range constraintIDs {
		if err := s.C.LinkTestCaseConstraint(ctx, s.ProductID, tc.ID, id); err != nil {
			return nil, linkErr(err)
		}
	}
	for _, id := range envIDs {
		if err := s.C.AddTestCaseEnvironment(ctx, s.ProductID, tc.ID, id); err != nil {
			return nil, linkErr(err)
		}
	}
	return s.ShowTestCase(ctx, tc.ID)
}

// DeleteTestCase deletes a test case (developer role); campaigns keep its
// results under the title they copied. CLI only: the MCP server never deletes.
func (s *Session) DeleteTestCase(ctx context.Context, ref string) (*Ref, error) {
	tc, err := s.findTestCase(ctx, ref)
	if err != nil {
		return nil, err
	}
	if err := s.C.DeleteTestCase(ctx, s.ProductID, tc.ID); err != nil {
		return nil, err
	}
	return &Ref{ID: tc.ID, Identifier: ShortID(tc.ID), Title: tc.Title}, nil
}

func (s *Session) pyramidLevelID(ctx context.Context, ref string) (string, error) {
	levels, err := s.pyramidLevels(ctx)
	if err != nil {
		return "", err
	}
	l, err := match("pyramid level", ref, levels,
		func(l client.PyramidLevel) string { return l.ID },
		func(l client.PyramidLevel) string { return l.Name },
		func(l client.PyramidLevel) bool { return strings.EqualFold(l.Name, strings.TrimSpace(ref)) })
	if err != nil {
		return "", err
	}
	return l.ID, nil
}

func (s *Session) constraintIDs(ctx context.Context, refs []string) ([]string, error) {
	ids := make([]string, 0, len(refs))
	for _, ref := range refs {
		c, err := s.constraint(ctx, ref)
		if err != nil {
			return nil, err
		}
		ids = append(ids, c.ID)
	}
	return ids, nil
}

func (s *Session) findEnvironment(ctx context.Context, ref string) (client.RuntimeEnvironment, error) {
	envs, err := s.environments(ctx)
	if err != nil {
		return client.RuntimeEnvironment{}, err
	}
	return match("runtime environment", ref, envs,
		func(e client.RuntimeEnvironment) string { return e.ID },
		func(e client.RuntimeEnvironment) string { return e.Name },
		func(e client.RuntimeEnvironment) bool { return strings.EqualFold(e.Name, strings.TrimSpace(ref)) })
}

// environmentIDs resolves environment names, dropping repeats.
func (s *Session) environmentIDs(ctx context.Context, refs []string) ([]string, error) {
	var ids []string
	for _, ref := range refs {
		e, err := s.findEnvironment(ctx, ref)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(ids, e.ID) {
			ids = append(ids, e.ID)
		}
	}
	return ids, nil
}

// --- Campaigns ---

// CampaignDetail is a campaign with its description and every result.
type CampaignDetail struct {
	CampaignView
	Description string       `json:"description"`
	Results     []ResultView `json:"results"`
}

// findCampaign resolves a campaign by name, ID or ID prefix; an empty ref
// means the active campaign.
func (s *Session) findCampaign(ctx context.Context, ref string) (client.Campaign, error) {
	campaigns, err := s.campaigns(ctx)
	if err != nil {
		return client.Campaign{}, err
	}
	if ref = strings.TrimSpace(ref); ref == "" {
		for _, c := range campaigns {
			if c.Status == "active" {
				return c, nil
			}
		}
		return client.Campaign{}, errors.New("no testing campaign is active; name the campaign")
	}
	return match("campaign", ref, campaigns, func(x client.Campaign) string { return x.ID },
		func(x client.Campaign) string { return x.Name },
		func(x client.Campaign) bool { return strings.EqualFold(x.Name, ref) })
}

// ListCampaigns lists every campaign with its verdict and counts, active
// first, then drafts, then closed ones.
func (s *Session) ListCampaigns(ctx context.Context) ([]CampaignView, error) {
	campaigns, err := s.campaigns(ctx)
	if err != nil {
		return nil, err
	}
	order := map[string]int{"active": 0, "draft": 1, "closed": 2}
	sorted := slices.Clone(campaigns)
	slices.SortStableFunc(sorted, func(a, b client.Campaign) int { return order[a.Status] - order[b.Status] })
	out := make([]CampaignView, 0, len(sorted))
	for _, c := range sorted {
		v, err := s.campaignView(ctx, c)
		if err != nil {
			return nil, err
		}
		out = append(out, *v)
	}
	return out, nil
}

// ShowCampaign returns a campaign (the active one for an empty ref) with all
// its results, each carrying the ID that recording a result needs.
func (s *Session) ShowCampaign(ctx context.Context, ref string) (*CampaignDetail, error) {
	c, err := s.findCampaign(ctx, ref)
	if err != nil {
		return nil, err
	}
	view, err := s.campaignView(ctx, c)
	if err != nil {
		return nil, err
	}
	results, err := s.C.CampaignResults(ctx, s.ProductID, c.ID)
	if err != nil {
		return nil, err
	}
	envNames, err := s.environmentNames(ctx)
	if err != nil {
		return nil, err
	}
	tests, err := s.C.TestCases(ctx, s.ProductID, "")
	if err != nil {
		return nil, err
	}
	tcByID := map[string]client.TestCase{}
	for _, tc := range tests {
		tcByID[tc.ID] = tc
	}
	var defectIDs map[string]string
	d := &CampaignDetail{CampaignView: *view, Description: c.Description, Results: []ResultView{}}
	for _, r := range results {
		if len(r.DefectIDs) > 0 && defectIDs == nil {
			defectIDs = s.defectIdentifiers(ctx)
		}
		title := r.TestTitle
		if r.TestCaseID == "" {
			title += " (deleted)"
		}
		v := ResultView{
			ID: r.ID, Campaign: c.Name, CampaignStatus: c.Status,
			TestCase:       &Ref{ID: r.TestCaseID, Identifier: ShortID(r.TestCaseID), Title: title},
			TestIdentifier: tcByID[r.TestCaseID].TestIdentifier, Environment: resultEnvironment(r, envNames),
			Status: r.Status, ExecutedAt: r.ExecutedAt,
		}
		v.setDefects(r.DefectIDs, defectIDs)
		d.Results = append(d.Results, v)
	}
	return d, nil
}

// campaignDate accepts YYYY-MM-DD or an RFC 3339 time, as the web form does;
// empty stays empty (no date).
func campaignDate(what, v string) (string, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return "", nil
	}
	if _, err := time.Parse(time.DateOnly, v); err == nil {
		return v + "T00:00:00Z", nil
	}
	if _, err := time.Parse(time.RFC3339, v); err == nil {
		return v, nil
	}
	return "", fmt.Errorf("%s must be a date like 2026-12-31, not %q", what, v)
}

// testCaseIDs resolves test case references, dropping repeats.
func (s *Session) testCaseIDs(ctx context.Context, refs []string) ([]string, error) {
	var ids []string
	for _, ref := range refs {
		tc, err := s.findTestCase(ctx, ref)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(ids, tc.ID) {
			ids = append(ids, tc.ID)
		}
	}
	return ids, nil
}

// NewCampaign creates a draft campaign.
type NewCampaign struct {
	Name        string   `json:"name" jsonschema:"campaign name, e.g. Release 1.2"`
	Description string   `json:"description,omitempty" jsonschema:"Markdown description"`
	StartsAt    string   `json:"starts_at,omitempty" jsonschema:"planned start date, e.g. 2026-12-01"`
	EndsAt      string   `json:"ends_at,omitempty" jsonschema:"planned end date, e.g. 2026-12-31"`
	TestCases   []string `json:"test_cases" jsonschema:"the test cases to run (test identifier, short ID or ID); at least one"`
}

// CreateCampaign creates a draft campaign with its test cases (owner role).
// The campaign gets one pending result per test case and environment.
func (s *Session) CreateCampaign(ctx context.Context, in NewCampaign) (*CampaignDetail, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return nil, errors.New("a name is required")
	}
	if len(in.TestCases) == 0 {
		return nil, errors.New("a campaign needs at least one test case")
	}
	body := client.CampaignCreate{Name: name, Description: in.Description}
	var err error
	if body.StartsAt, err = campaignDate("the start date", in.StartsAt); err != nil {
		return nil, err
	}
	if body.EndsAt, err = campaignDate("the end date", in.EndsAt); err != nil {
		return nil, err
	}
	if body.TestCaseIDs, err = s.testCaseIDs(ctx, in.TestCases); err != nil {
		return nil, err
	}
	c, err := s.C.CreateCampaign(ctx, s.ProductID, body)
	if err != nil {
		return nil, err
	}
	s.forget("campaigns")
	return s.ShowCampaign(ctx, c.ID)
}

// CampaignChange changes a campaign that is not closed; nil fields stay.
type CampaignChange struct {
	Campaign    string  `json:"campaign" jsonschema:"the campaign: name or ID"`
	Name        *string `json:"name,omitempty" jsonschema:"new name"`
	Description *string `json:"description,omitempty" jsonschema:"new Markdown description, replacing the whole text; empty clears it"`
	StartsAt    *string `json:"starts_at,omitempty" jsonschema:"new start date, e.g. 2026-12-01; empty clears it"`
	EndsAt      *string `json:"ends_at,omitempty" jsonschema:"new end date; empty clears it"`
}

// UpdateCampaign changes a campaign's name, description or dates (owner role).
func (s *Session) UpdateCampaign(ctx context.Context, in CampaignChange) (*CampaignDetail, error) {
	if in.Name == nil && in.Description == nil && in.StartsAt == nil && in.EndsAt == nil {
		return nil, errors.New("nothing to change: give a name, description, start or end date")
	}
	patch := client.CampaignPatch{Description: in.Description}
	if in.Name != nil {
		n := strings.TrimSpace(*in.Name)
		if n == "" {
			return nil, errors.New("the name cannot be empty")
		}
		patch.Name = &n
	}
	for _, d := range []struct {
		what   string
		in     *string
		target **string
	}{{"the start date", in.StartsAt, &patch.StartsAt}, {"the end date", in.EndsAt, &patch.EndsAt}} {
		if d.in == nil {
			continue
		}
		v, err := campaignDate(d.what, *d.in)
		if err != nil {
			return nil, err
		}
		*d.target = &v
	}
	c, err := s.findCampaign(ctx, in.Campaign)
	if err != nil {
		return nil, err
	}
	if _, err := s.C.UpdateCampaign(ctx, s.ProductID, c.ID, patch); err != nil {
		return nil, err
	}
	s.forget("campaigns")
	return s.ShowCampaign(ctx, c.ID)
}

// CampaignScope adds test cases to a draft campaign, or removes them.
type CampaignScope struct {
	Campaign  string   `json:"campaign" jsonschema:"the draft campaign: name or ID"`
	TestCases []string `json:"test_cases" jsonschema:"test cases to add (test identifier, short ID or ID)"`
	// Remove takes the test cases out instead; CLI only.
	Remove bool `json:"-"`
}

// ChangeCampaignScope adds test cases to a draft campaign or removes them
// (owner role). Adding one already in scope changes nothing; removing one
// that is not is an error, raised before anything is removed.
func (s *Session) ChangeCampaignScope(ctx context.Context, in CampaignScope) (*CampaignDetail, error) {
	if len(in.TestCases) == 0 {
		return nil, errors.New("name at least one test case")
	}
	c, err := s.findCampaign(ctx, in.Campaign)
	if err != nil {
		return nil, err
	}
	ids, err := s.testCaseIDs(ctx, in.TestCases)
	if err != nil {
		return nil, err
	}
	if !in.Remove {
		if err := s.C.AddCampaignTestCases(ctx, s.ProductID, c.ID, ids); err != nil {
			return nil, err
		}
		return s.ShowCampaign(ctx, c.ID)
	}
	results, err := s.C.CampaignResults(ctx, s.ProductID, c.ID)
	if err != nil {
		return nil, err
	}
	inScope := map[string]bool{}
	for _, r := range results {
		inScope[r.TestCaseID] = true
	}
	for i, id := range ids {
		if !inScope[id] {
			return nil, fmt.Errorf("test case %s is not in campaign %q", in.TestCases[i], c.Name)
		}
	}
	for _, id := range ids {
		if err := s.C.RemoveCampaignTestCase(ctx, s.ProductID, c.ID, id); err != nil {
			return nil, err
		}
	}
	return s.ShowCampaign(ctx, c.ID)
}

// CampaignRef names a campaign.
type CampaignRef struct {
	Campaign string `json:"campaign" jsonschema:"the campaign: name or ID"`
}

// ActivateCampaign starts a draft campaign (owner role); only one campaign
// can be active at a time.
func (s *Session) ActivateCampaign(ctx context.Context, in CampaignRef) (*CampaignDetail, error) {
	if strings.TrimSpace(in.Campaign) == "" {
		return nil, errors.New("name the campaign to activate")
	}
	c, err := s.findCampaign(ctx, in.Campaign)
	if err != nil {
		return nil, err
	}
	if _, err := s.C.ActivateCampaign(ctx, s.ProductID, c.ID); err != nil {
		return nil, err
	}
	s.forget("campaigns")
	return s.ShowCampaign(ctx, c.ID)
}

// CampaignClose closes a campaign.
type CampaignClose struct {
	Campaign string `json:"campaign,omitempty" jsonschema:"the campaign: name or ID; omit for the active one"`
	Force    bool   `json:"force,omitempty" jsonschema:"close it even though results are still pending, blocked or awaiting a retest"`
}

// CloseCampaign closes an active campaign, freezing its results (owner role).
func (s *Session) CloseCampaign(ctx context.Context, in CampaignClose) (*CampaignDetail, error) {
	c, err := s.findCampaign(ctx, in.Campaign)
	if err != nil {
		return nil, err
	}
	if _, err := s.C.CloseCampaign(ctx, s.ProductID, c.ID, in.Force); err != nil {
		var ae *client.APIError
		if errors.As(err, &ae) && ae.Code == "CAMPAIGN_INCOMPLETE" {
			return nil, fmt.Errorf("%w; force closes it anyway", err)
		}
		return nil, err
	}
	s.forget("campaigns")
	return s.ShowCampaign(ctx, c.ID)
}

// DeleteCampaign deletes a campaign with its results (owner role). CLI only.
func (s *Session) DeleteCampaign(ctx context.Context, ref string) (*Ref, error) {
	if strings.TrimSpace(ref) == "" {
		return nil, errors.New("name the campaign to delete")
	}
	c, err := s.findCampaign(ctx, ref)
	if err != nil {
		return nil, err
	}
	if err := s.C.DeleteCampaign(ctx, s.ProductID, c.ID); err != nil {
		return nil, err
	}
	s.forget("campaigns")
	return &Ref{ID: c.ID, Title: c.Name}, nil
}

var resultStatuses = []string{"passed", "failed", "blocked", "skipped", "retest", "pending"}

// ResultChange records the outcome of running a test case in a campaign.
type ResultChange struct {
	Campaign    string `json:"campaign,omitempty" jsonschema:"the campaign: name or ID; omit for the active one"`
	TestCase    string `json:"test_case" jsonschema:"the test case: test identifier, short ID or ID"`
	Environment string `json:"environment,omitempty" jsonschema:"runtime environment (name or ID); needed when the test case runs in several"`
	Status      string `json:"status" jsonschema:"passed, failed, blocked, skipped, retest or pending"`
	// Defects are the defects a failure shows (FR-173).
	Defects []string `json:"defects,omitempty" jsonschema:"the defects a failure shows, e.g. DF-17; failed needs at least one (report it with create_defect first). They replace the defects on the result, so name all of them"`
}

// RecordResult sets a campaign result's status (tester role). The result is
// found by test case and, where the test case runs in several environments,
// by environment.
func (s *Session) RecordResult(ctx context.Context, in ResultChange) (*CampaignDetail, error) {
	status := strings.ToLower(strings.TrimSpace(in.Status))
	if !slices.Contains(resultStatuses, status) {
		return nil, fmt.Errorf("status must be one of %s, not %q", strings.Join(resultStatuses, ", "), in.Status)
	}
	if status == "failed" && len(in.Defects) == 0 {
		return nil, errors.New("a failed result needs the defect it shows, e.g. DF-17")
	}
	if strings.TrimSpace(in.TestCase) == "" {
		return nil, errors.New("a test case is required")
	}
	c, err := s.findCampaign(ctx, in.Campaign)
	if err != nil {
		return nil, err
	}
	tc, err := s.findTestCase(ctx, in.TestCase)
	if err != nil {
		return nil, err
	}
	envID := ""
	if in.Environment != "" {
		e, err := s.findEnvironment(ctx, in.Environment)
		if err != nil {
			return nil, err
		}
		envID = e.ID
	}
	var defectIDs []string
	for _, ref := range in.Defects {
		d, err := s.findDefect(ctx, ref)
		if err != nil {
			return nil, err
		}
		defectIDs = append(defectIDs, d.ID)
	}
	results, err := s.C.CampaignResults(ctx, s.ProductID, c.ID)
	if err != nil {
		return nil, err
	}
	var candidates []client.CampaignResult
	for _, r := range results {
		if r.TestCaseID == tc.ID && (envID == "" || r.EnvironmentID == envID) {
			candidates = append(candidates, r)
		}
	}
	switch {
	case len(candidates) == 0 && envID != "":
		return nil, fmt.Errorf("campaign %q has no result for test case %s in environment %s", c.Name, in.TestCase, in.Environment)
	case len(candidates) == 0:
		return nil, fmt.Errorf("test case %s is not in campaign %q", in.TestCase, c.Name)
	case len(candidates) > 1:
		envNames, err := s.environmentNames(ctx)
		if err != nil {
			return nil, err
		}
		var names []string
		for _, r := range candidates {
			names = append(names, resultEnvironment(r, envNames))
		}
		return nil, fmt.Errorf("test case %s runs in several environments (%s); name one", in.TestCase, strings.Join(names, ", "))
	}
	if _, err := s.C.SetCampaignResult(ctx, s.ProductID, c.ID, candidates[0].ID, status, defectIDs); err != nil {
		return nil, err
	}
	return s.ShowCampaign(ctx, c.ID)
}
