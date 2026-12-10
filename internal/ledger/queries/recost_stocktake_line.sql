-- Sets the live line ?5 of the stocktake ?4 to cost ?1 at version ?2, changed at
-- ?3 (Unix milliseconds) by a re-costing. It changes nothing unless the line
-- still costs ?6, the cost the re-costing was worked out from.
UPDATE stocktake_lines
SET line_cost = ?1, cause = 'recost', version = ?2, updated_at = ?3
WHERE stocktake_id = ?4 AND line_no = ?5 AND removed_at IS NULL AND line_cost = ?6;
