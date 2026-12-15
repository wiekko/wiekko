-- A failed campaign result can have several defects (FR-173). Each result
-- keeps the defect it had; position holds the order they were recorded in.
CREATE TABLE IF NOT EXISTS campaign_result_defects (
    result_id UUID NOT NULL REFERENCES campaign_results(id) ON DELETE CASCADE,
    defect_id UUID NOT NULL REFERENCES defects(id) ON DELETE CASCADE,
    position  INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (result_id, defect_id)
);
CREATE INDEX IF NOT EXISTS idx_campaign_result_defects_defect_id ON campaign_result_defects(defect_id);

INSERT INTO campaign_result_defects (result_id, defect_id)
SELECT id, defect_id FROM campaign_results WHERE defect_id IS NOT NULL;

DROP INDEX IF EXISTS idx_campaign_results_defect_id;
ALTER TABLE campaign_results DROP COLUMN defect_id;

-- The defects of a result at the time of an event: 'added' or 'removed' by it,
-- or 'kept'. Events from before this migration only know the defect on
-- record, so it counts as kept.
CREATE TABLE IF NOT EXISTS campaign_result_event_defects (
    event_id  UUID NOT NULL REFERENCES campaign_result_events(id) ON DELETE CASCADE,
    defect_id UUID NOT NULL REFERENCES defects(id) ON DELETE CASCADE,
    change    TEXT NOT NULL DEFAULT 'kept',
    position  INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (event_id, defect_id)
);
-- Serves the defect verification trail: find the results a defect ever touched.
CREATE INDEX IF NOT EXISTS idx_campaign_result_event_defects_defect_id ON campaign_result_event_defects(defect_id);

INSERT INTO campaign_result_event_defects (event_id, defect_id)
SELECT id, defect_id FROM campaign_result_events WHERE defect_id IS NOT NULL;

DROP INDEX IF EXISTS idx_campaign_result_events_defect_id;
ALTER TABLE campaign_result_events DROP COLUMN defect_id;
