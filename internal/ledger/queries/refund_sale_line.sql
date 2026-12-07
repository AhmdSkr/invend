-- Sets what the live line ?4 of the sale ?3 has had refunded to the sum of
-- its live refund lines, at version ?1, changed at ?2 (Unix milliseconds) by
-- a refund. Its quantity, price and cost stay. It changes nothing unless the
-- line is still at version ?5.
UPDATE sale_lines
SET refunded = (
		SELECT coalesce(sum(f.quantity), 0)
		FROM refund_lines AS f
		WHERE f.sale_line_id = sale_lines.id AND f.removed_at IS NULL
	),
	cause = 'refund', version = ?1, updated_at = ?2
WHERE sale_id = ?3 AND line_no = ?4 AND removed_at IS NULL AND version = ?5;
