// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package store

import (
	"context"
	"database/sql"
	"slices"

	"wiekko.net/internal/model"
)

// CampaignResultEventStore defines data access operations for the immutable
// campaign result status change log (FR-48).
type CampaignResultEventStore interface {
	Create(ctx context.Context, ev *model.CampaignResultEvent) error
	ListByResultID(ctx context.Context, resultID string) ([]*model.CampaignResultEvent, error)
	ListByCampaignID(ctx context.Context, campaignID string) ([]*model.CampaignResultEvent, error)
	ListByDefectTrail(ctx context.Context, defectID string) ([]*model.CampaignResultEvent, error)
	CountsByCampaignID(ctx context.Context, campaignID string) (map[string]int, error)
}

type campaignResultEventStore struct {
	db *DB
}

const campaignResultEventColumns = `id, result_id, campaign_id, user_id,
	from_status, to_status, source, revision, branch, created_at`

func scanCampaignResultEvent(sc scanner) (*model.CampaignResultEvent, error) {
	var ev model.CampaignResultEvent
	var userID sql.NullString
	if err := sc.Scan(&ev.ID, &ev.ResultID, &ev.CampaignID, &userID,
		&ev.FromStatus, &ev.ToStatus, &ev.Source, &ev.Revision, &ev.Branch, &ev.CreatedAt); err != nil {
		return nil, err
	}
	ev.UserID = userID.String
	return &ev, nil
}

// How an event affected a defect (campaign_result_event_defects.change).
const (
	eventDefectKept    = "kept"
	eventDefectAdded   = "added"
	eventDefectRemoved = "removed"
)

func (s *campaignResultEventStore) Create(ctx context.Context, ev *model.CampaignResultEvent) error {
	return s.db.InTx(ctx, func(ctx context.Context) error {
		if _, err := s.db.ExecContext(ctx,
			`INSERT INTO campaign_result_events (`+campaignResultEventColumns+`)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			ev.ID, ev.ResultID, ev.CampaignID, nullableText(ev.UserID),
			ev.FromStatus, ev.ToStatus, ev.Source, ev.Revision, ev.Branch, ev.CreatedAt,
		); err != nil {
			return err
		}
		position := 0
		insert := func(defectID, change string) error {
			_, err := s.db.ExecContext(ctx,
				`INSERT INTO campaign_result_event_defects (event_id, defect_id, change, position) VALUES (?, ?, ?, ?)`,
				ev.ID, defectID, change, position)
			position++
			return err
		}
		for _, id := range ev.DefectIDs {
			change := eventDefectKept
			if slices.Contains(ev.AddedDefectIDs, id) {
				change = eventDefectAdded
			}
			if err := insert(id, change); err != nil {
				return err
			}
		}
		for _, id := range ev.RemovedDefectIDs {
			if err := insert(id, eventDefectRemoved); err != nil {
				return err
			}
		}
		return nil
	})
}

// listBy runs one indexed scan of the log and adds the events' defects.
func (s *campaignResultEventStore) listBy(ctx context.Context, where, arg string) ([]*model.CampaignResultEvent, error) {
	events, err := s.scanEvents(ctx, where, arg)
	if err != nil || len(events) == 0 {
		return nil, err
	}
	byID := make(map[string]*model.CampaignResultEvent, len(events))
	for _, ev := range events {
		byID[ev.ID] = ev
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT event_id, defect_id, change FROM campaign_result_event_defects
		 WHERE event_id IN (SELECT id FROM campaign_result_events WHERE `+where+`)
		 ORDER BY event_id, position, defect_id`, arg)
	if err != nil {
		return nil, err
	}
	defer closeRows(rows)
	for rows.Next() {
		var eventID, defectID, change string
		if err := rows.Scan(&eventID, &defectID, &change); err != nil {
			return nil, err
		}
		ev := byID[eventID]
		if ev == nil {
			continue
		}
		if change == eventDefectRemoved {
			ev.RemovedDefectIDs = append(ev.RemovedDefectIDs, defectID)
			continue
		}
		ev.DefectIDs = append(ev.DefectIDs, defectID)
		if change == eventDefectAdded {
			ev.AddedDefectIDs = append(ev.AddedDefectIDs, defectID)
		}
	}
	return events, rows.Err()
}

// scanEvents reads the matching events, oldest first. Timestamps are
// second-precision and a batch retest stamps every event it writes with the same
// instant, so id breaks ties to keep the order stable between calls.
func (s *campaignResultEventStore) scanEvents(ctx context.Context, where, arg string) ([]*model.CampaignResultEvent, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+campaignResultEventColumns+` FROM campaign_result_events
		 WHERE `+where+` ORDER BY created_at, id`, arg)
	if err != nil {
		return nil, err
	}
	defer closeRows(rows)

	var events []*model.CampaignResultEvent
	for rows.Next() {
		ev, err := scanCampaignResultEvent(rows)
		if err != nil {
			return nil, err
		}
		events = append(events, ev)
	}
	return events, rows.Err()
}

func (s *campaignResultEventStore) ListByResultID(ctx context.Context, resultID string) ([]*model.CampaignResultEvent, error) {
	return s.listBy(ctx, "result_id = ?", resultID)
}

func (s *campaignResultEventStore) ListByCampaignID(ctx context.Context, campaignID string) ([]*model.CampaignResultEvent, error) {
	return s.listBy(ctx, "campaign_id = ?", campaignID)
}

// ListByDefectTrail returns the complete history of every result the defect ever
// touched, not just the events that name it.
//
// A passing verdict clears the result's defects, and later events no longer name
// them. Selecting the results first and then taking their whole history
// reconstructs the loop end to end.
func (s *campaignResultEventStore) ListByDefectTrail(ctx context.Context, defectID string) ([]*model.CampaignResultEvent, error) {
	return s.listBy(ctx,
		`result_id IN (SELECT e.result_id FROM campaign_result_events e
		   JOIN campaign_result_event_defects ed ON ed.event_id = e.id WHERE ed.defect_id = ?)`,
		defectID)
}

// CountsByCampaignID returns how many status changes each result in the campaign
// has accumulated, keyed by result id. A result that was set once has exactly
// one, so a count above one means the verdict was changed afterwards. Events
// that only changed a failed result's defects do not count (FR-173).
func (s *campaignResultEventStore) CountsByCampaignID(ctx context.Context, campaignID string) (map[string]int, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT result_id, COUNT(*) FROM campaign_result_events
		 WHERE campaign_id = ? AND from_status <> to_status GROUP BY result_id`, campaignID)
	if err != nil {
		return nil, err
	}
	defer closeRows(rows)

	counts := make(map[string]int)
	for rows.Next() {
		var resultID string
		var n int
		if err := rows.Scan(&resultID, &n); err != nil {
			return nil, err
		}
		counts[resultID] = n
	}
	return counts, rows.Err()
}
