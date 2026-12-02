-- The items whose IDs are in the JSON array ?1, archived ones too, each with
-- its SKU, name, unit (empty for none) and the stock it has on hand now. An
-- ID with no item has no row.
SELECT i.id, i.sku, i.name, coalesce(i.unit, ''), coalesce(s.quantity, 0), coalesce(s.value, 0)
FROM items AS i
LEFT JOIN item_stock AS s ON s.item_id = i.id
WHERE i.id IN (SELECT value FROM json_each(?1));
