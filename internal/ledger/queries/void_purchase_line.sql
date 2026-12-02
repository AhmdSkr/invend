-- Removes the live line ?4 of the purchase ?3 at version ?2, at ?1 (Unix
-- milliseconds), by a void.
UPDATE purchase_lines
SET removed_at = ?1, cause = 'void', version = ?2, updated_at = ?1
WHERE purchase_id = ?3 AND line_no = ?4 AND removed_at IS NULL;
