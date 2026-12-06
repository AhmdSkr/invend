-- Restores the line ?4 of the purchase ?3, removed by a void, at version ?2,
-- at ?1 (Unix milliseconds).
UPDATE purchase_lines
SET removed_at = NULL, cause = 'restore', version = ?2, updated_at = ?1
WHERE purchase_id = ?3 AND line_no = ?4 AND removed_at IS NOT NULL AND cause = 'void';
