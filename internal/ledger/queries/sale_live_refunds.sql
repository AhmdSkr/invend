-- Every live refund of the sale ?1, oldest first by created_at then ID, with
-- its version, the highest across its header and every line, removed ones
-- too, and each of its live lines in line order with the line's item. A live
-- refund with no live line comes back as one row whose line columns are NULL.
SELECT r.id,
	max(r.version, coalesce((SELECT max(x.version) FROM refund_lines AS x WHERE x.refund_id = r.id), 0)),
	l.line_no, l.item_id
FROM refunds AS r
LEFT JOIN refund_lines AS l ON l.refund_id = r.id AND l.removed_at IS NULL
WHERE r.sale_id = ?1 AND r.voided_at IS NULL
ORDER BY r.created_at, r.id, l.line_no;
