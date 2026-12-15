-- Every item, archived ones too, by ID, with its tags ordered and joined by
-- commas as item.sql has them, the deployment's currency code (NULL before one
-- is set), and the units on hand and what they cost, 0 for an item with no
-- stock row. At most ?1 rows.
SELECT i.id, i.sku, i.name, i.description, i.unit, i.category, i.selling_price, c.code,
	i.low_stock_threshold, i.archived_at, i.created_at, i.updated_at,
	coalesce(s.quantity, 0), coalesce(s.value, 0),
	(SELECT coalesce(group_concat(tag, ','), '')
	FROM (SELECT tag FROM item_tags WHERE item_id = i.id ORDER BY tag)) AS tags
FROM items AS i
LEFT JOIN item_stock AS s ON s.item_id = i.id
LEFT JOIN currency AS c ON c.id = 1
ORDER BY i.id
LIMIT ?1;
