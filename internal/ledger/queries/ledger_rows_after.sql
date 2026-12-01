-- Up to ?7 of the item ?1's ledger rows after the row (?2 at, ?3 kind, ?4
-- document, ?5 line, ?6 version) in the order newest first, as ledger_rows.sql
-- gives them, balance, unit cost and unit price included but no total.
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
		ROWS BETWEEN UNBOUNDED PRECEDING AND CURRENT ROW) AS balance
	FROM keyed
),
page AS (
	SELECT * FROM ranked
	WHERE (at, krank, document_id, line_no, version) < (?2,
		CASE ?3 WHEN 'purchase' THEN 1 WHEN 'stocktake' THEN 2 WHEN 'sale' THEN 3
			WHEN 'refund' THEN 4 WHEN 'return' THEN 5 ELSE 6 END,
		?4, ?5, ?6)
	ORDER BY at DESC, krank DESC, document_id DESC, line_no DESC, version DESC
	LIMIT ?7
)
SELECT g.kind, g.document_id, g.line_no, g.version, g.at, g.quantity, g.balance,
	CASE WHEN l.version = g.version THEN l.unit_cost ELSE h.unit_cost END,
	CASE WHEN sl.version = g.version THEN sl.unit_price ELSE sh.unit_price END
FROM page AS g
LEFT JOIN purchase_lines AS l ON g.kind = 'purchase' AND l.purchase_id = g.document_id AND l.line_no = g.line_no
LEFT JOIN purchase_lines_history AS h ON h.id = l.id AND h.version = g.version
LEFT JOIN sale_lines AS sl ON g.kind = 'sale' AND sl.sale_id = g.document_id AND sl.line_no = g.line_no
LEFT JOIN sale_lines_history AS sh ON sh.id = sl.id AND sh.version = g.version
ORDER BY g.at DESC, g.krank DESC, g.document_id DESC, g.line_no DESC, g.version DESC;
