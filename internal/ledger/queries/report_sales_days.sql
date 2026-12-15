-- What was bought, returned, sold and refunded in the documents made from ?1
-- up to but not including ?2 (Unix milliseconds), of the items in the category
-- ?3 (matched exactly) or of any when it is NULL. One row for each moment and
-- kind, with the units and the money of the live lines, counted as in
-- report_sales_items.sql. The caller puts the moments into days.
WITH lines (kind, at, item_id, quantity, money) AS (
	SELECT 'purchase', d.created_at, l.item_id, l.quantity, l.quantity * l.unit_cost
	FROM purchase_lines AS l
	JOIN purchases AS d ON d.id = l.purchase_id
	WHERE l.removed_at IS NULL AND d.created_at >= ?1 AND d.created_at < ?2
	UNION ALL
	SELECT 'return', d.created_at, l.item_id, l.quantity, l.quantity * p.unit_cost
	FROM purchase_return_lines AS l
	JOIN purchase_returns AS d ON d.id = l.purchase_return_id
	JOIN purchase_lines AS p ON p.id = l.purchase_line_id
	WHERE l.removed_at IS NULL AND d.created_at >= ?1 AND d.created_at < ?2
	UNION ALL
	SELECT 'sale', d.created_at, l.item_id, l.quantity, l.quantity * l.unit_price
	FROM sale_lines AS l
	JOIN sales AS d ON d.id = l.sale_id
	WHERE l.removed_at IS NULL AND d.created_at >= ?1 AND d.created_at < ?2
	UNION ALL
	SELECT 'refund', d.created_at, l.item_id, l.quantity, l.quantity * s.unit_price
	FROM refund_lines AS l
	JOIN refunds AS d ON d.id = l.refund_id
	JOIN sale_lines AS s ON s.id = l.sale_line_id
	WHERE l.removed_at IS NULL AND d.created_at >= ?1 AND d.created_at < ?2
)
SELECT lines.kind, lines.at, sum(lines.quantity), sum(lines.money)
FROM lines
JOIN items AS i ON i.id = lines.item_id
WHERE ?3 IS NULL OR i.category = ?3
GROUP BY lines.kind, lines.at;
