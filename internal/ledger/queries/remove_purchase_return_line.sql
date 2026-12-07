-- Removes the live line ?4 of the return ?3 at version ?2, at ?1 (Unix
-- milliseconds), by an edit. Its quantity stays. It changes nothing unless
-- the line's version is below ?2.
UPDATE purchase_return_lines
SET removed_at = ?1, cause = 'edit', version = ?2, updated_at = ?1
WHERE purchase_return_id = ?3 AND line_no = ?4 AND removed_at IS NULL AND version < ?2;
