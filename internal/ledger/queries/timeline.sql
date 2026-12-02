-- The item ?1's live lines in ledger order (at, kind, document, line), with
-- what a replay of its stock needs: a purchase line's unit cost and a sale
-- line's stored cost, the other one 0. The quantity is positive; the kind
-- says which way it moves. One statement, so the whole timeline is from one
-- moment.
SELECT g.kind, g.document_id, g.line_no, g.at, abs(g.quantity),
	coalesce(pl.unit_cost, 0), coalesce(sl.line_cost, 0)
FROM ledger_corrected AS g
LEFT JOIN purchase_lines AS pl ON g.kind = 'purchase' AND pl.purchase_id = g.document_id AND pl.line_no = g.line_no
LEFT JOIN sale_lines AS sl ON g.kind = 'sale' AND sl.sale_id = g.document_id AND sl.line_no = g.line_no
WHERE g.item_id = ?1
ORDER BY g.at,
	CASE g.kind WHEN 'purchase' THEN 1 WHEN 'stocktake' THEN 2 WHEN 'sale' THEN 3
		WHEN 'refund' THEN 4 WHEN 'return' THEN 5 ELSE 6 END,
	g.document_id, g.line_no;
