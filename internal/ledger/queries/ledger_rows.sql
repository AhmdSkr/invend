-- A page of the item ?1's ledger rows, newest first, each with the running
-- balance of the item's quantity up to and including it, in ledger order
-- (at, kind, document, line, version). {view} is replaced by the name of a
-- ledger view from a fixed list before the statement is prepared. The balance
-- and the total are computed over all the item's rows before the page is cut,
-- which skips ?3 rows and keeps ?2. The last column is how many rows the item
-- has in the view; a page past the end has no rows and so no total. A
-- purchase row carries the unit cost its line had at that version, and a sale
-- row the unit price, each from the line itself or its history; the views
-- carry neither, and a sale line's cost is never read. A refund row carries
-- the unit price its sale line holds now and the sale's ID, and a return row
-- the unit cost its purchase line holds now and the purchase's ID, the
-- parent column before the total. They are looked up for the page's rows
-- only.
WITH keyed AS (
	SELECT kind, document_id, line_no, version, at, quantity,
		CASE kind WHEN 'purchase' THEN 1 WHEN 'stocktake' THEN 2 WHEN 'sale' THEN 3
			WHEN 'refund' THEN 4 WHEN 'return' THEN 5 ELSE 6 END AS krank
	FROM {view}
	WHERE item_id = ?1
),
ranked AS (
	SELECT *, sum(quantity) OVER (
		ORDER BY at, krank, document_id, line_no, version
		ROWS BETWEEN UNBOUNDED PRECEDING AND CURRENT ROW) AS balance,
		count(*) OVER () AS total
	FROM keyed
),
page AS (
	SELECT * FROM ranked
	ORDER BY at DESC, krank DESC, document_id DESC, line_no DESC, version DESC
	LIMIT ?2 OFFSET ?3
)
SELECT g.kind, g.document_id, g.line_no, g.version, g.at, g.quantity, g.balance,
	CASE g.kind WHEN 'return' THEN rpl.unit_cost
		ELSE CASE WHEN l.version = g.version THEN l.unit_cost ELSE h.unit_cost END END,
	CASE g.kind WHEN 'refund' THEN rsl.unit_price
		ELSE CASE WHEN sl.version = g.version THEN sl.unit_price ELSE sh.unit_price END END,
	CASE g.kind WHEN 'refund' THEN rf.sale_id WHEN 'return' THEN pr.purchase_id END,
	g.total
FROM page AS g
LEFT JOIN purchase_lines AS l ON g.kind = 'purchase' AND l.purchase_id = g.document_id AND l.line_no = g.line_no
LEFT JOIN purchase_lines_history AS h ON h.id = l.id AND h.version = g.version
LEFT JOIN sale_lines AS sl ON g.kind = 'sale' AND sl.sale_id = g.document_id AND sl.line_no = g.line_no
LEFT JOIN sale_lines_history AS sh ON sh.id = sl.id AND sh.version = g.version
LEFT JOIN refunds AS rf ON g.kind = 'refund' AND rf.id = g.document_id
LEFT JOIN refund_lines AS rl ON rl.refund_id = rf.id AND rl.line_no = g.line_no
LEFT JOIN sale_lines AS rsl ON rsl.id = rl.sale_line_id
LEFT JOIN purchase_returns AS pr ON g.kind = 'return' AND pr.id = g.document_id
LEFT JOIN purchase_return_lines AS prl ON prl.purchase_return_id = pr.id AND prl.line_no = g.line_no
LEFT JOIN purchase_lines AS rpl ON rpl.id = prl.purchase_line_id
ORDER BY g.at DESC, g.krank DESC, g.document_id DESC, g.line_no DESC, g.version DESC;
