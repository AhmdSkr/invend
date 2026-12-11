-- Every item, archived ones too, by ID, with its SKU, name, unit (empty for
-- none) and the stock stored for it. An item with no stock row holds none.
SELECT i.id, i.sku, i.name, coalesce(i.unit, ''), coalesce(s.quantity, 0), coalesce(s.value, 0)
FROM items AS i
LEFT JOIN item_stock AS s ON s.item_id = i.id
ORDER BY i.id;
