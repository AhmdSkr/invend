-- Every live line of a sale dated from ?1 up to but not including ?2, in Unix
-- milliseconds, with its sale's ID and date, its item's ID, SKU, name and
-- category (empty for none), and its units, unit price and cost. A voided sale
-- has no live line, so no row. Lines of one sale are together, in line order.
SELECT d.id, d.created_at, l.item_id, i.sku, i.name, coalesce(i.category, ''),
	l.quantity, l.unit_price, l.line_cost
FROM sales AS d
JOIN sale_lines AS l ON l.sale_id = d.id AND l.removed_at IS NULL
JOIN items AS i ON i.id = l.item_id
WHERE d.created_at >= ?1 AND d.created_at < ?2
ORDER BY d.id, l.line_no;
