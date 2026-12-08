-- Up to ?2 items, the active ones first and then the archived, each by name
-- ignoring ASCII case, then ID, each with the stock it has on hand now and its
-- listed price; an item with no stock row holds none. ?1 is a LIKE pattern in
-- lower case, or NULL for no search; lower() and the pattern both fold ASCII
-- only, so the search ignores case whatever case_sensitive_like says.
SELECT i.id, i.sku, i.name, i.unit, coalesce(s.quantity, 0), coalesce(s.value, 0), i.archived_at IS NOT NULL,
	i.selling_price
FROM items AS i
LEFT JOIN item_stock AS s ON s.item_id = i.id
WHERE (?1 IS NULL OR lower(i.sku) LIKE ?1 ESCAPE '\' OR lower(i.name) LIKE ?1 ESCAPE '\')
ORDER BY i.archived_at IS NOT NULL, i.name COLLATE NOCASE, i.id
LIMIT ?2;
