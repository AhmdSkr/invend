-- The item ?1's live lines in ledger order (at, kind, document, line), with
-- what a replay of its stock needs: a purchase line's unit cost or a
-- stocktake line's typed one, and the stored cost of a sale, waste or
-- stocktake line, the other one 0, and the sale and line number a refund line
-- names, 0 on other lines. A stocktake line's quantity is its change made
-- positive; up says it found more than the books held, and typed that it has a
-- unit cost. The quantity is positive; the kind says which way it moves. A return is not a row: the purchase line it names counts as
-- its quantity less its live return lines, however late they came, and a line
-- with none left is left out. One statement, so the whole timeline is from one
-- moment.
SELECT g.kind, g.document_id, g.line_no, g.at, abs(g.quantity) - coalesce(rt.quantity, 0),
	coalesce(pl.unit_cost, tl.unit_cost, 0), coalesce(sl.line_cost, wl.line_cost, tl.line_cost, 0),
	coalesce(rs.sale_id, 0), coalesce(rs.line_no, 0),
	coalesce(tl.counted > tl.expected, 0), coalesce(tl.unit_cost IS NOT NULL, 0)
FROM ledger_corrected AS g
LEFT JOIN purchase_lines AS pl ON g.kind = 'purchase' AND pl.purchase_id = g.document_id AND pl.line_no = g.line_no
LEFT JOIN (
	SELECT purchase_line_id, sum(quantity) AS quantity
	FROM purchase_return_lines
	WHERE item_id = ?1 AND removed_at IS NULL
	GROUP BY purchase_line_id
) AS rt ON rt.purchase_line_id = pl.id
LEFT JOIN sale_lines AS sl ON g.kind = 'sale' AND sl.sale_id = g.document_id AND sl.line_no = g.line_no
LEFT JOIN waste_lines AS wl ON g.kind = 'waste' AND wl.waste_id = g.document_id AND wl.line_no = g.line_no
LEFT JOIN stocktake_lines AS tl ON g.kind = 'stocktake' AND tl.stocktake_id = g.document_id AND tl.line_no = g.line_no
LEFT JOIN refund_lines AS fl ON g.kind = 'refund' AND fl.refund_id = g.document_id AND fl.line_no = g.line_no
LEFT JOIN sale_lines AS rs ON rs.id = fl.sale_line_id
WHERE g.item_id = ?1 AND g.kind <> 'return'
	AND abs(g.quantity) - coalesce(rt.quantity, 0) <> 0
ORDER BY g.at,
	CASE g.kind WHEN 'purchase' THEN 1 WHEN 'stocktake' THEN 2 WHEN 'sale' THEN 3
		WHEN 'refund' THEN 4 WHEN 'return' THEN 5 ELSE 6 END,
	g.document_id, g.line_no;
