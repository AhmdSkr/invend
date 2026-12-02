-- Removes the live line ?4 of the sale ?3 at version ?2, at ?1 (Unix
-- milliseconds), by an edit. It changes nothing unless the line is still at
-- version ?5.
UPDATE sale_lines
SET removed_at = ?1, cause = 'edit', version = ?2, updated_at = ?1
WHERE sale_id = ?3 AND line_no = ?4 AND removed_at IS NULL AND version = ?5;
