-- Sets what the live line ?4 of the purchase ?3 has had returned to the sum of
-- its live return lines, at version ?1, changed at ?2 (Unix milliseconds) by a
-- return. Its quantity and unit cost stay. It changes nothing unless the line
-- is still at version ?5.
UPDATE purchase_lines
SET returned = (
		SELECT coalesce(sum(r.quantity), 0)
		FROM purchase_return_lines AS r
		WHERE r.purchase_line_id = purchase_lines.id AND r.removed_at IS NULL
	),
	cause = 'return', version = ?1, updated_at = ?2
WHERE purchase_id = ?3 AND line_no = ?4 AND removed_at IS NULL AND version = ?5;
