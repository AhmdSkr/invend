-- The items whose IDs are in the JSON array ?1, archived ones too, by ID,
-- each with the stock it has on hand now and its listed price; an ID with no
-- item has no row.
SELECT i.id, i.sku, i.name, i.unit, coalesce(s.quantity, 0), coalesce(s.value, 0), i.archived_at IS NOT NULL,
	i.selling_price
FROM items AS i
LEFT JOIN item_stock AS s ON s.item_id = i.id
WHERE i.id IN (SELECT value FROM json_each(?1))
ORDER BY i.id;
