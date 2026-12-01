-- The fallback for a page past the end, which has no total of its own: counts
-- what list_sales.sql lists; see there for ?1 to ?6.
SELECT count(*)
FROM sales AS s
LEFT JOIN action_audit AS mk ON mk.resource = 'sales' AND mk.resource_id = s.id AND mk.version = 1
WHERE (?1 IS NULL
		OR lower(s.client) LIKE ?1 ESCAPE '\' OR lower(s.reference) LIKE ?1 ESCAPE '\' OR lower(s.note) LIKE ?1 ESCAPE '\'
		OR EXISTS (
			SELECT 1 FROM sale_lines AS l JOIN items AS i ON i.id = l.item_id
			WHERE l.sale_id = s.id AND l.removed_at IS NULL
				AND (lower(i.sku) LIKE ?1 ESCAPE '\' OR lower(i.name) LIKE ?1 ESCAPE '\')))
	AND (?2 IS NULL OR EXISTS (
		SELECT 1 FROM sale_lines AS l
		WHERE l.sale_id = s.id AND l.removed_at IS NULL AND l.item_id = ?2))
	AND (?3 IS NULL OR s.created_at >= ?3)
	AND (?4 IS NULL OR s.created_at < ?4)
	AND (?5 IS NULL OR mk.user_id = ?5)
	AND (?6 OR s.voided_at IS NULL);
