-- Sets the live line ?6 of the purchase ?5 to quantity ?1 at unit cost ?2, at
-- version ?3, changed at ?4 (Unix milliseconds) by an edit.
UPDATE purchase_lines
SET quantity = ?1, unit_cost = ?2, cause = 'edit', version = ?3, updated_at = ?4
WHERE purchase_id = ?5 AND line_no = ?6 AND removed_at IS NULL;
