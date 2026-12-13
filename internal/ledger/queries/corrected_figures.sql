-- The item ?1's rows of the corrected ledger in ledger order (at, kind,
-- document, line), each with its document, its quantity and what its line is
-- worth: what a purchase's units cost, what a return's units cost on the
-- purchase line it names, and the stored cost of a sale, waste or stocktake
-- line, negative where stock goes out. A refund's value is left 0, as it is a
-- share the reader works out from the sale line it names: that line's ID,
-- quantity and cost, all 0 on other rows. The unit amount is a purchase line's
-- unit cost, or the unit price of a sale line or of the sale line a refund
-- names, and kept is the units of a purchase line not returned or of a sale
-- line not refunded, each 0 on other rows. One statement, so the rows are from
-- one moment.
SELECT g.kind, g.document_id, g.at, g.quantity,
	CASE g.kind
		WHEN 'purchase' THEN pl.quantity * pl.unit_cost
		WHEN 'return' THEN -(prl.quantity * rpl.unit_cost)
		WHEN 'sale' THEN -sl.line_cost
		WHEN 'waste' THEN -wl.line_cost
		WHEN 'stocktake' THEN CASE WHEN tl.counted > tl.expected THEN tl.line_cost ELSE -tl.line_cost END
		ELSE 0
	END,
	coalesce(pl.unit_cost, sl.unit_price, rs.unit_price, 0),
	coalesce(pl.quantity - pl.returned, sl.quantity - sl.refunded, 0),
	coalesce(rs.id, 0), coalesce(rs.quantity, 0), coalesce(rs.line_cost, 0)
FROM ledger_corrected AS g
LEFT JOIN purchase_lines AS pl ON g.kind = 'purchase' AND pl.purchase_id = g.document_id AND pl.line_no = g.line_no
LEFT JOIN purchase_return_lines AS prl ON g.kind = 'return' AND prl.purchase_return_id = g.document_id AND prl.line_no = g.line_no
LEFT JOIN purchase_lines AS rpl ON rpl.id = prl.purchase_line_id
LEFT JOIN sale_lines AS sl ON g.kind = 'sale' AND sl.sale_id = g.document_id AND sl.line_no = g.line_no
LEFT JOIN waste_lines AS wl ON g.kind = 'waste' AND wl.waste_id = g.document_id AND wl.line_no = g.line_no
LEFT JOIN stocktake_lines AS tl ON g.kind = 'stocktake' AND tl.stocktake_id = g.document_id AND tl.line_no = g.line_no
LEFT JOIN refund_lines AS fl ON g.kind = 'refund' AND fl.refund_id = g.document_id AND fl.line_no = g.line_no
LEFT JOIN sale_lines AS rs ON rs.id = fl.sale_line_id
WHERE g.item_id = ?1
ORDER BY g.at,
	CASE g.kind WHEN 'purchase' THEN 1 WHEN 'stocktake' THEN 2 WHEN 'sale' THEN 3
		WHEN 'refund' THEN 4 WHEN 'return' THEN 5 ELSE 6 END,
	g.document_id, g.line_no;
