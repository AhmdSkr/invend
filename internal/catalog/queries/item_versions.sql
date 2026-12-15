-- A page of the versions of item ?1, newest first: the live row, then each
-- kept one, with the action that made it when one was recorded. The columns
-- are item.sql's, the last the tags joined by commas as items_history keeps
-- them, then the action's user, way in, time and name, NULL when there is none.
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
	FROM items_history WHERE id = ?1
)
SELECT v.id, v.sku, v.name, v.description, v.unit, v.category, v.selling_price, v.low_stock_threshold,
	v.image_id,
	v.version, v.archived_at, v.created_at, v.updated_at,
	v.tags,
	a.user_id, a.via, a.at, a.action
FROM v LEFT JOIN action_audit AS a
	ON a.resource = 'items' AND a.resource_id = v.id AND a.version = v.version
ORDER BY v.version DESC
LIMIT ?2 OFFSET ?3;
