-- A page of the item ?1's ledger rows, newest first, each with the running
-- balance of the item's quantity up to and including it, in ledger order
-- (at, kind, document, line, version). {view} is replaced by the name of a
-- ledger view from a fixed list before the statement is prepared. The balance
-- and the total are computed over all the item's rows before the page is cut,
-- which skips ?3 rows and keeps ?2. The last column is how many rows the item
-- has in the view; a page past the end has no rows and so no total. A
-- purchase row carries the unit cost its line had at that version, and a sale
-- row the unit price, each from the line itself or its history; the views
-- carry neither, and a sale line's cost is never read. They are looked up for
-- the page's rows only.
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
	CASE WHEN l.version = g.version THEN l.unit_cost ELSE h.unit_cost END,
	CASE WHEN sl.version = g.version THEN sl.unit_price ELSE sh.unit_price END,
	g.total
FROM page AS g
LEFT JOIN purchase_lines AS l ON g.kind = 'purchase' AND l.purchase_id = g.document_id AND l.line_no = g.line_no
LEFT JOIN purchase_lines_history AS h ON h.id = l.id AND h.version = g.version
LEFT JOIN sale_lines AS sl ON g.kind = 'sale' AND sl.sale_id = g.document_id AND sl.line_no = g.line_no
LEFT JOIN sale_lines_history AS sh ON sh.id = sl.id AND sh.version = g.version
ORDER BY g.at DESC, g.krank DESC, g.document_id DESC, g.line_no DESC, g.version DESC;
