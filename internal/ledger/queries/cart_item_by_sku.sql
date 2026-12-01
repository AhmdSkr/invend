-- The active item whose SKU is ?1 ignoring ASCII case, with the stock it has
-- on hand now and its listed price; no row if there is none. ?1 is in lower
-- case; lower() folds ASCII only.
SELECT i.id, i.sku, i.name, i.unit, coalesce(s.quantity, 0), coalesce(s.value, 0), i.archived_at IS NOT NULL,
	i.selling_price
FROM items AS i
LEFT JOIN item_stock AS s ON s.item_id = i.id
WHERE i.archived_at IS NULL AND lower(i.sku) = ?1
LIMIT 1;
