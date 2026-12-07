-- Sets the live line ?5 of the return ?4 to quantity ?1 at version ?2,
-- changed at ?3 (Unix milliseconds) by an edit. It changes nothing unless the
-- line's version is below ?2.
UPDATE purchase_return_lines
SET quantity = ?1, cause = 'edit', version = ?2, updated_at = ?3
WHERE purchase_return_id = ?4 AND line_no = ?5 AND removed_at IS NULL AND version < ?2;
