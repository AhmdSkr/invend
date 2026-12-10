-- Sets the live line ?5 of the waste ?4 to quantity ?1 at version ?6, changed
-- at ?3 (Unix milliseconds) by an edit. ?2 is what the units taken out now
-- cost. It changes nothing unless the line is still at version ?7.
UPDATE waste_lines
SET quantity = ?1, line_cost = ?2, cause = 'edit', version = ?6, updated_at = ?3
WHERE waste_id = ?4 AND line_no = ?5 AND removed_at IS NULL AND version = ?7;
