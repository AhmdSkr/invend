-- Up to ?7 of the item ?1's ledger rows after the row (?2 at, ?3 kind, ?4
-- document, ?5 line, ?6 version) in the order newest first, as ledger_rows.sql
-- gives them, balance, unit cost, unit price and parent ID included but no
-- total.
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
	CASE g.kind WHEN 'return' THEN rpl.unit_cost
		ELSE CASE WHEN l.version = g.version THEN l.unit_cost ELSE h.unit_cost END END,
	CASE g.kind WHEN 'refund' THEN rsl.unit_price
		ELSE CASE WHEN sl.version = g.version THEN sl.unit_price ELSE sh.unit_price END END,
	CASE g.kind WHEN 'refund' THEN rf.sale_id WHEN 'return' THEN pr.purchase_id END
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
