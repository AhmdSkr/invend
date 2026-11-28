-- What the item ? has on hand and its latest cost, in one read; no row if
-- there is no such item, archived or not. An item with no stock row holds
-- none. The latest cost is the unit cost of the item's last live purchase
-- line in ledger order, or NULL when it has none.
SELECT coalesce(s.quantity, 0), coalesce(s.value, 0),
	(SELECT l.unit_cost
		FROM ledger_corrected AS c
		JOIN purchase_lines AS l ON l.purchase_id = c.document_id AND l.line_no = c.line_no
		WHERE c.item_id = i.id AND c.kind = 'purchase'
		ORDER BY c.at DESC, c.document_id DESC, c.line_no DESC
		LIMIT 1)
FROM items AS i
LEFT JOIN item_stock AS s ON s.item_id = i.id
WHERE i.id = ?;
