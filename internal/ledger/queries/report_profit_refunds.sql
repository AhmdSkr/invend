-- Every live refund line of each sale line that has one in a refund made from
-- ?1 up to but not including ?2, in Unix milliseconds, those made outside the
-- range too, as a refund's cost is its share counted after the refunds before
-- it. In ledger order, each with when it was made, the sale line it names, its
-- item's ID, SKU, name and category (empty for none), its units, and that sale
-- line's unit price, quantity and cost.
WITH recent AS (
	SELECT DISTINCT l.sale_line_id
	FROM refunds AS r
	JOIN refund_lines AS l ON l.refund_id = r.id AND l.removed_at IS NULL
	WHERE r.created_at >= ?1 AND r.created_at < ?2
)
SELECT r.created_at, l.sale_line_id, s.item_id, i.sku, i.name, coalesce(i.category, ''),
	l.quantity, s.unit_price, s.quantity, s.line_cost
FROM recent
JOIN refund_lines AS l ON l.sale_line_id = recent.sale_line_id AND l.removed_at IS NULL
JOIN refunds AS r ON r.id = l.refund_id
JOIN sale_lines AS s ON s.id = l.sale_line_id
JOIN items AS i ON i.id = s.item_id
ORDER BY r.created_at, r.id, l.line_no;
