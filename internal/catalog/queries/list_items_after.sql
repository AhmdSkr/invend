-- Up to ?6 items with an ID above ?5, by ID, filtered as list_items.sql, in
-- its columns.
SELECT id, sku, name, description, unit, category, selling_price, low_stock_threshold,
	image_id,
	version, archived_at, created_at, updated_at,
	(SELECT coalesce(group_concat(tag, ','), '')
	FROM (SELECT tag FROM item_tags WHERE item_id = items.id ORDER BY tag)) AS tags
FROM items
WHERE (?1 IS NULL OR lower(sku) LIKE ?1 ESCAPE '\' OR lower(name) LIKE ?1 ESCAPE '\')
	AND (?2 IS NULL OR category = ?2)
	AND (?3 OR archived_at IS NULL)
	AND (NOT ?4 OR (archived_at IS NULL
		AND coalesce((SELECT quantity FROM item_stock WHERE item_id = items.id), 0) <= low_stock_threshold))
	AND id > ?5
ORDER BY id
LIMIT ?6;
