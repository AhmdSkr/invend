-- ?1 is a JSON array of [item ID, version] pairs. For each pair, that version
-- of the item and the one before it, wherever each is kept, in the columns of
-- item.sql.
WITH want (id, version) AS (
	SELECT value ->> 0, value ->> 1 FROM json_each(?1)
),
v AS (
	SELECT i.id, i.sku, i.name, i.description, i.unit, i.category, i.selling_price, i.low_stock_threshold,
		i.image_id,
		i.version, i.archived_at, i.created_at, i.updated_at,
		(SELECT coalesce(group_concat(tag, ','), '')
		FROM (SELECT tag FROM item_tags WHERE item_id = i.id ORDER BY tag)) AS tags
	FROM items AS i WHERE i.id IN (SELECT id FROM want)
	UNION ALL
	SELECT id, sku, name, description, unit, category, selling_price, low_stock_threshold,
		image_id,
		version, archived_at, created_at, updated_at,
		tags
	FROM items_history WHERE id IN (SELECT id FROM want)
)
SELECT id, sku, name, description, unit, category, selling_price, low_stock_threshold,
	image_id,
	version, archived_at, created_at, updated_at,
	tags
FROM v
WHERE EXISTS (
	SELECT 1 FROM want
	WHERE want.id = v.id AND v.version IN (want.version, want.version - 1)
)
ORDER BY id, version;
