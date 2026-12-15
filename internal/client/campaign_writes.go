// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package client

import (
	"context"
	"net/http"
)

// Writes for manual test cases and testing campaigns (DF-8). Payloads carry
// IDs; resolving names is the caller's job.

// AddTestCaseEnvironment adds a runtime environment to a test case's matrix
// (developer role).
func (c *Client) AddTestCaseEnvironment(ctx context.Context, productID, testCaseID, environmentID string) error {
	body := map[string]string{"environment_id": environmentID}
	return c.Do(ctx, http.MethodPost, productPath(productID, "test-cases", testCaseID, "environments"), body, nil)
}

// RemoveTestCaseEnvironment removes it again.
func (c *Client) RemoveTestCaseEnvironment(ctx context.Context, productID, testCaseID, environmentID string) error {
	return c.Do(ctx, http.MethodDelete, productPath(productID, "test-cases", testCaseID, "environments", environmentID), nil, nil)
}

// DeleteTestCase deletes a test case (developer role).
func (c *Client) DeleteTestCase(ctx context.Context, productID, id string) error {
	return c.Do(ctx, http.MethodDelete, productPath(productID, "test-cases", id), nil, nil)
}

// CampaignCreate is the payload of CreateCampaign.
type CampaignCreate struct {
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	StartsAt    string   `json:"starts_at,omitempty"`
	EndsAt      string   `json:"ends_at,omitempty"`
	TestCaseIDs []string `json:"test_case_ids"`
}

// CreateCampaign creates a draft campaign with its test cases (owner role).
func (c *Client) CreateCampaign(ctx context.Context, productID string, in CampaignCreate) (*Campaign, error) {
	return send[Campaign](ctx, c, http.MethodPost, productPath(productID, "campaigns"), in)
}

// CampaignPatch is a partial update; nil fields are left unchanged.
type CampaignPatch struct {
	Name        *string `json:"name,omitempty"`
	Description *string `json:"description,omitempty"`
	StartsAt    *string `json:"starts_at,omitempty"`
	EndsAt      *string `json:"ends_at,omitempty"`
}

// UpdateCampaign patches a campaign that is not closed (owner role).
func (c *Client) UpdateCampaign(ctx context.Context, productID, id string, p CampaignPatch) (*Campaign, error) {
	return send[Campaign](ctx, c, http.MethodPatch, productPath(productID, "campaigns", id), p)
}

// AddCampaignTestCases adds test cases to a draft campaign (owner role).
func (c *Client) AddCampaignTestCases(ctx context.Context, productID, id string, testCaseIDs []string) error {
	body := map[string][]string{"test_case_ids": testCaseIDs}
	return c.Do(ctx, http.MethodPost, productPath(productID, "campaigns", id, "test-cases"), body, nil)
}

// RemoveCampaignTestCase removes a test case from a draft campaign (owner role).
func (c *Client) RemoveCampaignTestCase(ctx context.Context, productID, id, testCaseID string) error {
	return c.Do(ctx, http.MethodDelete, productPath(productID, "campaigns", id, "test-cases", testCaseID), nil, nil)
}

// ActivateCampaign starts a draft campaign (owner role).
func (c *Client) ActivateCampaign(ctx context.Context, productID, id string) (*Campaign, error) {
	return send[Campaign](ctx, c, http.MethodPost, productPath(productID, "campaigns", id, "activate"), struct{}{})
}

// CloseCampaign closes an active campaign (owner role). Without force the
// server refuses a campaign with incomplete results (409 CAMPAIGN_INCOMPLETE).
func (c *Client) CloseCampaign(ctx context.Context, productID, id string, force bool) (*Campaign, error) {
	body := map[string]bool{"force": force}
	return send[Campaign](ctx, c, http.MethodPost, productPath(productID, "campaigns", id, "close"), body)
}

// DeleteCampaign deletes a campaign with its results (owner role).
func (c *Client) DeleteCampaign(ctx context.Context, productID, id string) error {
	return c.Do(ctx, http.MethodDelete, productPath(productID, "campaigns", id), nil, nil)
}

// SetCampaignResult records a result's status (tester role); a failed
// result needs at least one defect. The defects replace those on the result.
func (c *Client) SetCampaignResult(ctx context.Context, productID, campaignID, resultID, status string, defectIDs []string) (*CampaignResult, error) {
	body := map[string]any{"status": status}
	if len(defectIDs) > 0 {
		body["defect_ids"] = defectIDs
	}
	return send[CampaignResult](ctx, c, http.MethodPatch, productPath(productID, "campaigns", campaignID, "results", resultID), body)
}
