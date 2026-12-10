-- Removes the live line ?4 of the stocktake ?3 at version ?2, at ?1 (Unix
-- milliseconds), by a void. It changes nothing unless the line is still at
-- version ?5.
UPDATE stocktake_lines
SET removed_at = ?1, cause = 'void', version = ?2, updated_at = ?1
WHERE stocktake_id = ?3 AND line_no = ?4 AND removed_at IS NULL AND version = ?5;
