-- The live lines of the item ?1 that store something other than what can be
-- told without a replay: the comparison, the document's kind, ID, line number
-- and date, what is stored and what it should be. A sale line's refunded is
-- the sum of its live refund lines, a purchase line's returned the sum of its
-- live return lines, and a stocktake line with no change costs 0; having no
-- row in the timeline, it is not reached by a replay. Removed lines are left
-- alone.
SELECT 'refunded' AS comparison, 'sale' AS kind, l.sale_id AS document_id, l.line_no, s.created_at AS at,
	l.refunded AS stored, coalesce(f.quantity, 0) AS expected
FROM sale_lines AS l
JOIN sales AS s ON s.id = l.sale_id
LEFT JOIN (
	SELECT sale_line_id, sum(quantity) AS quantity
	FROM refund_lines
	WHERE item_id = ?1 AND removed_at IS NULL
	GROUP BY sale_line_id
) AS f ON f.sale_line_id = l.id
WHERE l.item_id = ?1 AND l.removed_at IS NULL AND l.refunded <> coalesce(f.quantity, 0)
UNION ALL
SELECT 'returned', 'purchase', l.purchase_id, l.line_no, p.created_at, l.returned, coalesce(r.quantity, 0)
FROM purchase_lines AS l
JOIN purchases AS p ON p.id = l.purchase_id
LEFT JOIN (
	SELECT purchase_line_id, sum(quantity) AS quantity
	FROM purchase_return_lines
	WHERE item_id = ?1 AND removed_at IS NULL
	GROUP BY purchase_line_id
) AS r ON r.purchase_line_id = l.id
WHERE l.item_id = ?1 AND l.removed_at IS NULL AND l.returned <> coalesce(r.quantity, 0)
UNION ALL
SELECT 'line_cost', 'stocktake', l.stocktake_id, l.line_no, s.created_at, l.line_cost, 0
FROM stocktake_lines AS l
JOIN stocktakes AS s ON s.id = l.stocktake_id
WHERE l.item_id = ?1 AND l.removed_at IS NULL AND l.counted = l.expected AND l.line_cost <> 0;
