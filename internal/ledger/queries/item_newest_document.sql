-- When the newest document with a line of the item ?1 was made, voided ones
-- included, in Unix milliseconds, or NULL when there is none.
SELECT max(at) FROM (
	SELECT max(d.created_at) AS at FROM purchase_lines AS l JOIN purchases AS d ON d.id = l.purchase_id WHERE l.item_id = ?1
	UNION ALL
	SELECT max(d.created_at) FROM sale_lines AS l JOIN sales AS d ON d.id = l.sale_id WHERE l.item_id = ?1
	UNION ALL
	SELECT max(d.created_at) FROM refund_lines AS l JOIN refunds AS d ON d.id = l.refund_id WHERE l.item_id = ?1
	UNION ALL
	SELECT max(d.created_at) FROM purchase_return_lines AS l JOIN purchase_returns AS d ON d.id = l.purchase_return_id WHERE l.item_id = ?1
	UNION ALL
	SELECT max(d.created_at) FROM waste_lines AS l JOIN wastes AS d ON d.id = l.waste_id WHERE l.item_id = ?1
	UNION ALL
	SELECT max(d.created_at) FROM stocktake_lines AS l JOIN stocktakes AS d ON d.id = l.stocktake_id WHERE l.item_id = ?1
);
