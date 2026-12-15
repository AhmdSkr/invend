-- Version ?2 of item ?1 and the one before it, newest first, in the columns of
-- item_versions.sql, then the item's current version.
WITH v AS (
	SELECT id, sku, name, description, unit, category, selling_price, low_stock_threshold,
		image_id,
		version, archived_at, created_at, updated_at,
		(SELECT coalesce(group_concat(tag, ','), '')
		FROM (SELECT tag FROM item_tags WHERE item_id = ?1 ORDER BY tag)) AS tags
	FROM items WHERE id = ?1
	UNION ALL
	SELECT id, sku, name, description, unit, category, selling_price, low_stock_threshold,
		image_id,
		version, archived_at, created_at, updated_at,
		tags
	FROM items_history WHERE id = ?1 AND version IN (?2, ?2 - 1)
)
SELECT v.id, v.sku, v.name, v.description, v.unit, v.category, v.selling_price, v.low_stock_threshold,
	v.image_id,
	v.version, v.archived_at, v.created_at, v.updated_at,
	v.tags,
	a.user_id, a.via, a.at, a.action,
	(SELECT version FROM items WHERE id = ?1)
FROM v LEFT JOIN action_audit AS a
	ON a.resource = 'items' AND a.resource_id = v.id AND a.version = v.version
WHERE v.version IN (?2, ?2 - 1)
ORDER BY v.version DESC;
