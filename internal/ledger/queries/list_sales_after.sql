-- Up to ?9 sales after the one made at ?7 with ID ?8 in the order newest
-- first, filtered as list_sales.sql, whose ?1 to ?6 are described there.
SELECT s.id, s.client, s.reference,
	(SELECT count(*) FROM sale_lines AS l WHERE l.sale_id = s.id
		AND (s.voided_at IS NULL AND l.removed_at IS NULL
				OR s.voided_at IS NOT NULL AND l.removed_at IS NOT NULL AND l.version = s.version)),
	(SELECT coalesce(sum(l.quantity * l.unit_price), 0) FROM sale_lines AS l
		WHERE l.sale_id = s.id
			AND (s.voided_at IS NULL AND l.removed_at IS NULL
				OR s.voided_at IS NOT NULL AND l.removed_at IS NOT NULL AND l.version = s.version)),
	(SELECT coalesce(sum(l.refunded * l.unit_price), 0) FROM sale_lines AS l
		WHERE l.sale_id = s.id
			AND (s.voided_at IS NULL AND l.removed_at IS NULL
				OR s.voided_at IS NOT NULL AND l.removed_at IS NOT NULL AND l.version = s.version)),
	s.voided_at IS NULL
		AND EXISTS (SELECT 1 FROM sale_lines AS l WHERE l.sale_id = s.id AND l.removed_at IS NULL)
		AND NOT EXISTS (SELECT 1 FROM sale_lines AS l
			WHERE l.sale_id = s.id AND l.removed_at IS NULL AND l.refunded <> l.quantity),
	mk.user_id, u.name, s.created_at, s.voided_at
FROM sales AS s
LEFT JOIN action_audit AS mk ON mk.resource = 'sales' AND mk.resource_id = s.id AND mk.version = 1
LEFT JOIN users AS u ON u.id = mk.user_id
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
	AND (?6 OR s.voided_at IS NULL)
	AND (s.created_at, s.id) < (?7, ?8)
ORDER BY s.created_at DESC, s.id DESC
LIMIT ?9;
