-- Every item holding stock, archived ones too, with its quantity and what it
-- is worth, its category ('' for none), and when its newest row in the corrected
-- ledger was made (Unix milliseconds), NULL for none. ?1 is a category matched
-- exactly, or NULL for any.
WITH newest AS (
	SELECT item_id, max(at) AS at FROM ledger_corrected GROUP BY item_id
)
SELECT i.id, i.sku, i.name, coalesce(i.category, ''), s.quantity, s.value, newest.at
FROM item_stock AS s
JOIN items AS i ON i.id = s.item_id
LEFT JOIN newest ON newest.item_id = i.id
WHERE s.quantity <> 0 AND (?1 IS NULL OR i.category = ?1);
