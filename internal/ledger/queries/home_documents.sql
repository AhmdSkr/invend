-- The documents of every kind but refunds made from ?1 on, in Unix
-- milliseconds, each with what its live lines come to: the price of a sale's,
-- the cost of a purchase's or waste's, what a return's units cost on the
-- purchase lines they name, and the cost a stocktake's lines took in less what
-- they took out. The last column is what a sale's goods cost, 0 for the other
-- kinds. A voided document has no live line, so no row. Refunds are read by
-- home_refunds.sql, as their cost is a share.
SELECT 'purchase', d.created_at, sum(l.quantity * l.unit_cost), 0
FROM purchases AS d
JOIN purchase_lines AS l ON l.purchase_id = d.id AND l.removed_at IS NULL
WHERE d.created_at >= ?1
GROUP BY d.id
UNION ALL
SELECT 'return', d.created_at, sum(l.quantity * pl.unit_cost), 0
FROM purchase_returns AS d
JOIN purchase_return_lines AS l ON l.purchase_return_id = d.id AND l.removed_at IS NULL
JOIN purchase_lines AS pl ON pl.id = l.purchase_line_id
WHERE d.created_at >= ?1
GROUP BY d.id
UNION ALL
SELECT 'sale', d.created_at, sum(l.quantity * l.unit_price), sum(l.line_cost)
FROM sales AS d
JOIN sale_lines AS l ON l.sale_id = d.id AND l.removed_at IS NULL
WHERE d.created_at >= ?1
GROUP BY d.id
UNION ALL
SELECT 'waste', d.created_at, sum(l.line_cost), 0
FROM wastes AS d
JOIN waste_lines AS l ON l.waste_id = d.id AND l.removed_at IS NULL
WHERE d.created_at >= ?1
GROUP BY d.id
UNION ALL
SELECT 'stocktake', d.created_at,
	sum(CASE WHEN l.counted > l.expected THEN l.line_cost ELSE -l.line_cost END), 0
FROM stocktakes AS d
JOIN stocktake_lines AS l ON l.stocktake_id = d.id AND l.removed_at IS NULL
WHERE d.created_at >= ?1
GROUP BY d.id;
