-- Restores the line ?4 of the return ?3, removed by a void, at version ?2, at
-- ?1 (Unix milliseconds). Its quantity stays. It changes nothing unless the
-- line's version is below ?2.
UPDATE purchase_return_lines
SET removed_at = NULL, cause = 'restore', version = ?2, updated_at = ?1
WHERE purchase_return_id = ?3 AND line_no = ?4 AND removed_at IS NOT NULL AND cause = 'void' AND version < ?2;
