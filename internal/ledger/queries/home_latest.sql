-- The newest ?1 documents of every kind, newest first by when they were made,
-- voided ones included. Each has its kind, ID, the sale of a refund or the
-- purchase of a return (0 for other kinds), when it was made, whether it is
-- voided, and the total its own list shows, NULL for a stocktake, whose list
-- shows none. A total is over the lines the document holds: the live ones, or
-- for a voided one those its void removed, told apart as each kind's list
-- does. Two of one moment are in ledger order, newest first. The totals are
-- added up only for the documents picked.
WITH latest AS (
	SELECT * FROM (SELECT 'purchase' AS kind, 1 AS rank, id, 0 AS parent_id, created_at, voided_at, version
		FROM purchases ORDER BY created_at DESC, id DESC LIMIT ?1)
	UNION ALL
	SELECT * FROM (SELECT 'stocktake', 2, id, 0, created_at, voided_at, version
		FROM stocktakes ORDER BY created_at DESC, id DESC LIMIT ?1)
	UNION ALL
	SELECT * FROM (SELECT 'sale', 3, id, 0, created_at, voided_at, version
		FROM sales ORDER BY created_at DESC, id DESC LIMIT ?1)
	UNION ALL
	SELECT * FROM (SELECT 'refund', 4, id, sale_id, created_at, voided_at, version
		FROM refunds ORDER BY created_at DESC, id DESC LIMIT ?1)
	UNION ALL
	SELECT * FROM (SELECT 'return', 5, id, purchase_id, created_at, voided_at, version
		FROM purchase_returns ORDER BY created_at DESC, id DESC LIMIT ?1)
	UNION ALL
	SELECT * FROM (SELECT 'waste', 6, id, 0, created_at, voided_at, version
		FROM wastes ORDER BY created_at DESC, id DESC LIMIT ?1)
	ORDER BY created_at DESC, rank DESC, id DESC
	LIMIT ?1
)
SELECT d.kind, d.id, d.parent_id, d.created_at, d.voided_at IS NOT NULL,
	CASE d.kind
		WHEN 'purchase' THEN (SELECT coalesce(sum(l.quantity * l.unit_cost), 0) FROM purchase_lines AS l
			WHERE l.purchase_id = d.id
				AND (d.voided_at IS NULL AND l.removed_at IS NULL
					OR d.voided_at IS NOT NULL AND l.removed_at IS NOT NULL AND l.version = d.version))
		WHEN 'sale' THEN (SELECT coalesce(sum(l.quantity * l.unit_price), 0) FROM sale_lines AS l
			WHERE l.sale_id = d.id
				AND (d.voided_at IS NULL AND l.removed_at IS NULL
					OR d.voided_at IS NOT NULL AND l.removed_at IS NOT NULL AND l.version = d.version))
		WHEN 'refund' THEN (SELECT coalesce(sum(l.quantity * s.unit_price), 0) FROM refund_lines AS l
			JOIN sale_lines AS s ON s.id = l.sale_line_id
			WHERE l.refund_id = d.id AND (l.removed_at IS NULL OR (d.voided_at IS NOT NULL AND l.cause = 'void')))
		WHEN 'return' THEN (SELECT coalesce(sum(l.quantity * p.unit_cost), 0) FROM purchase_return_lines AS l
			JOIN purchase_lines AS p ON p.id = l.purchase_line_id
			WHERE l.purchase_return_id = d.id AND (l.removed_at IS NULL OR (d.voided_at IS NOT NULL AND l.cause = 'void')))
		WHEN 'waste' THEN (SELECT coalesce(sum(l.line_cost), 0) FROM waste_lines AS l
			WHERE l.waste_id = d.id
				AND (d.voided_at IS NULL AND l.removed_at IS NULL
					OR d.voided_at IS NOT NULL AND l.removed_at IS NOT NULL AND l.version = d.version))
	END
FROM latest AS d
ORDER BY d.created_at DESC, d.rank DESC, d.id DESC;
