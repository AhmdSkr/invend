-- A page of items by name ignoring ASCII case, then ID, in the columns of
-- item.sql, each with its tags. ?1 is a LIKE pattern in lower case, or NULL
-- for no search; lower() and the pattern both fold ASCII only, so the search
-- ignores case whatever case_sensitive_like says. ?2 is a category, matched
-- exactly, or NULL for any; ?3 includes archived items.
SELECT id, sku, name, description, unit, category, selling_price,
	image_id,
	version, archived_at, created_at, updated_at,
	(SELECT coalesce(group_concat(tag, ','), '')
	FROM (SELECT tag FROM item_tags WHERE item_id = items.id ORDER BY tag)) AS tags
FROM items
WHERE (?1 IS NULL OR lower(sku) LIKE ?1 ESCAPE '\' OR lower(name) LIKE ?1 ESCAPE '\')
	AND (?2 IS NULL OR category = ?2)
	AND (?3 OR archived_at IS NULL)
ORDER BY name COLLATE NOCASE, id
LIMIT ?4 OFFSET ?5;
