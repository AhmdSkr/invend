-- What was wasted and what stocktakes found in the documents made from ?1 up
-- to but not including ?2 (Unix milliseconds), of the items in the category
-- ?3 (matched exactly) or of any when it is NULL. One row for each item, by
-- name ignoring ASCII case, then ID: the units and cost wasted, and the
-- change the stocktakes found, counted less expected, in units and in cost,
-- the cost positive when they found more. Only live lines count.
WITH lines (at, item_id, wasted, waste_cost, found, found_cost) AS (
	SELECT d.created_at, l.item_id, l.quantity, l.line_cost, 0, 0
	FROM waste_lines AS l
	JOIN wastes AS d ON d.id = l.waste_id
	WHERE l.removed_at IS NULL AND d.created_at >= ?1 AND d.created_at < ?2
	UNION ALL
	SELECT d.created_at, l.item_id, 0, 0, l.counted - l.expected,
		CASE WHEN l.counted > l.expected THEN l.line_cost ELSE -l.line_cost END
	FROM stocktake_lines AS l
	JOIN stocktakes AS d ON d.id = l.stocktake_id
	WHERE l.removed_at IS NULL AND d.created_at >= ?1 AND d.created_at < ?2
)
SELECT i.id, i.sku, i.name, sum(lines.wasted), sum(lines.waste_cost), sum(lines.found), sum(lines.found_cost)
FROM lines
JOIN items AS i ON i.id = lines.item_id
WHERE ?3 IS NULL OR i.category = ?3
GROUP BY i.id
ORDER BY i.name COLLATE NOCASE, i.id;
