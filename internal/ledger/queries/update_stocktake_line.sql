-- Sets the live line ?6 of the stocktake ?5 to what was counted, ?1, and the
-- cost typed for each unit found, ?2, or NULL for none, at version ?7, changed
-- at ?4 (Unix milliseconds) by an edit. ?3 is what the units found or taken out
-- now cost. What the books expected never changes. It changes nothing unless
-- the line is still at version ?8.
UPDATE stocktake_lines
SET counted = ?1, unit_cost = ?2, line_cost = ?3, cause = 'edit', version = ?7, updated_at = ?4
WHERE stocktake_id = ?5 AND line_no = ?6 AND removed_at IS NULL AND version = ?8;
