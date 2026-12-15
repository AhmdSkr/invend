-- Every live refund line of each sale line that has one in a refund made from
-- ?1 on, in Unix milliseconds, those made before it too, as a refund's cost is
-- its share counted after them. In ledger order, each with when it was made,
-- the sale line it names, its units, and that sale line's unit price, quantity
-- and cost.
WITH recent AS (
	SELECT DISTINCT l.sale_line_id
	FROM refunds AS r
	JOIN refund_lines AS l ON l.refund_id = r.id AND l.removed_at IS NULL
	WHERE r.created_at >= ?1
)
SELECT r.created_at, l.sale_line_id, l.quantity, s.unit_price, s.quantity, s.line_cost
FROM recent
JOIN refund_lines AS l ON l.sale_line_id = recent.sale_line_id AND l.removed_at IS NULL
JOIN refunds AS r ON r.id = l.refund_id
JOIN sale_lines AS s ON s.id = l.sale_line_id
ORDER BY r.created_at, r.id, l.line_no;
