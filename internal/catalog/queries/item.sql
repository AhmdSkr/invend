-- Item ?1 with its tags, ordered ignoring ASCII case, joined by commas; a tag
-- never holds a comma.
SELECT id, sku, name, description, unit, category, selling_price, low_stock_threshold,
	image_id,
	version, archived_at, created_at, updated_at,
	(SELECT coalesce(group_concat(tag, ','), '')
	FROM (SELECT tag FROM item_tags WHERE item_id = ?1 ORDER BY tag)) AS tags
FROM items WHERE id = ?1;
