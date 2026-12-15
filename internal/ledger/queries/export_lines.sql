-- Every line of every document dated in [?1, ?2), in Unix milliseconds, one row
-- per line: the kind, document, line number, date, whether the document is
-- voided, the item and its SKU and name, the quantity, the expected count of a
-- stocktake line (NULL on other kinds), the unit amount (NULL for a waste or
-- stocktake line), and the line total. A stocktake line's quantity is what was
-- counted and its total the stored cost, negative when less was counted than
-- expected. A refund line has its sale line's unit price and a return line its
-- purchase line's unit cost. A line counts as the document holds it: a live
-- line, or for a voided document the lines its void removed, told apart as the
-- lists do. In ledger order: date, then kind (purchase, stocktake, sale,
-- refund, return, waste), document and line. At most ?3 rows.
SELECT kind, document_id, line_no, at, voided, item_id, i.sku, i.name, quantity, expected, unit_amount, total
FROM (
	SELECT 'purchase' AS kind, 1 AS rank, d.id AS document_id, l.line_no, d.created_at AS at,
		d.voided_at IS NOT NULL AS voided, l.item_id, l.quantity,
		NULL AS expected, l.unit_cost AS unit_amount, l.quantity * l.unit_cost AS total
	FROM purchases AS d JOIN purchase_lines AS l ON l.purchase_id = d.id
	WHERE d.created_at >= ?1 AND d.created_at < ?2
		AND (d.voided_at IS NULL AND l.removed_at IS NULL
			OR d.voided_at IS NOT NULL AND l.removed_at IS NOT NULL AND l.version = d.version)
	UNION ALL
	SELECT 'stocktake', 2, d.id, l.line_no, d.created_at, d.voided_at IS NOT NULL, l.item_id, l.counted,
		l.expected, NULL,
		CASE WHEN l.counted > l.expected THEN l.line_cost WHEN l.counted < l.expected THEN -l.line_cost ELSE 0 END
	FROM stocktakes AS d JOIN stocktake_lines AS l ON l.stocktake_id = d.id
	WHERE d.created_at >= ?1 AND d.created_at < ?2
		AND (d.voided_at IS NULL AND l.removed_at IS NULL
			OR d.voided_at IS NOT NULL AND l.removed_at IS NOT NULL AND l.version = d.version)
	UNION ALL
	SELECT 'sale', 3, d.id, l.line_no, d.created_at, d.voided_at IS NOT NULL, l.item_id, l.quantity,
		NULL, l.unit_price, l.quantity * l.unit_price
	FROM sales AS d JOIN sale_lines AS l ON l.sale_id = d.id
	WHERE d.created_at >= ?1 AND d.created_at < ?2
		AND (d.voided_at IS NULL AND l.removed_at IS NULL
			OR d.voided_at IS NOT NULL AND l.removed_at IS NOT NULL AND l.version = d.version)
	UNION ALL
	SELECT 'refund', 4, d.id, l.line_no, d.created_at, d.voided_at IS NOT NULL, l.item_id, l.quantity,
		NULL, s.unit_price, l.quantity * s.unit_price
	FROM refunds AS d JOIN refund_lines AS l ON l.refund_id = d.id
	JOIN sale_lines AS s ON s.id = l.sale_line_id
	WHERE d.created_at >= ?1 AND d.created_at < ?2
		AND (l.removed_at IS NULL OR (d.voided_at IS NOT NULL AND l.cause = 'void'))
	UNION ALL
	SELECT 'return', 5, d.id, l.line_no, d.created_at, d.voided_at IS NOT NULL, l.item_id, l.quantity,
		NULL, p.unit_cost, l.quantity * p.unit_cost
	FROM purchase_returns AS d JOIN purchase_return_lines AS l ON l.purchase_return_id = d.id
	JOIN purchase_lines AS p ON p.id = l.purchase_line_id
	WHERE d.created_at >= ?1 AND d.created_at < ?2
		AND (l.removed_at IS NULL OR (d.voided_at IS NOT NULL AND l.cause = 'void'))
	UNION ALL
	SELECT 'waste', 6, d.id, l.line_no, d.created_at, d.voided_at IS NOT NULL, l.item_id, l.quantity,
		NULL, NULL, l.line_cost
	FROM wastes AS d JOIN waste_lines AS l ON l.waste_id = d.id
	WHERE d.created_at >= ?1 AND d.created_at < ?2
		AND (d.voided_at IS NULL AND l.removed_at IS NULL
			OR d.voided_at IS NOT NULL AND l.removed_at IS NOT NULL AND l.version = d.version)
) AS x
JOIN items AS i ON i.id = x.item_id
ORDER BY at, rank, document_id, line_no
LIMIT ?3;
