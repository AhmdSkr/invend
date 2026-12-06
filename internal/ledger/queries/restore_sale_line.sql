-- Restores the line ?4 of the sale ?3, removed by a void, at version ?2, at ?1
-- (Unix milliseconds). ?6 is what its units cost now. It changes nothing
-- unless the line is still at version ?5.
UPDATE sale_lines
SET removed_at = NULL, line_cost = ?6, cause = 'restore', version = ?2, updated_at = ?1
WHERE sale_id = ?3 AND line_no = ?4 AND removed_at IS NOT NULL AND cause = 'void' AND version = ?5;
