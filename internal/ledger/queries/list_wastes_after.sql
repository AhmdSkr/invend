-- Up to ?9 wastes after the one made at ?7 with ID ?8 in the order newest
-- first, filtered as list_wastes.sql, whose ?1 to ?6 are described there.
SELECT w.id, w.note,
	(SELECT count(*) FROM waste_lines AS l WHERE l.waste_id = w.id
		AND (w.voided_at IS NULL AND l.removed_at IS NULL
				OR w.voided_at IS NOT NULL AND l.removed_at IS NOT NULL AND l.version = w.version)),
	(SELECT coalesce(sum(l.line_cost), 0) FROM waste_lines AS l
		WHERE l.waste_id = w.id
			AND (w.voided_at IS NULL AND l.removed_at IS NULL
				OR w.voided_at IS NOT NULL AND l.removed_at IS NOT NULL AND l.version = w.version)),
	mk.user_id, u.name, w.created_at, w.voided_at
FROM wastes AS w
LEFT JOIN action_audit AS mk ON mk.resource = 'waste' AND mk.resource_id = w.id AND mk.version = 1
LEFT JOIN users AS u ON u.id = mk.user_id
WHERE (?1 IS NULL
		OR lower(w.note) LIKE ?1 ESCAPE '\'
		OR EXISTS (
			SELECT 1 FROM waste_lines AS l JOIN items AS i ON i.id = l.item_id
			WHERE l.waste_id = w.id AND l.removed_at IS NULL
				AND (lower(i.sku) LIKE ?1 ESCAPE '\' OR lower(i.name) LIKE ?1 ESCAPE '\')))
	AND (?2 IS NULL OR EXISTS (
		SELECT 1 FROM waste_lines AS l
		WHERE l.waste_id = w.id AND l.removed_at IS NULL AND l.item_id = ?2))
	AND (?3 IS NULL OR w.created_at >= ?3)
	AND (?4 IS NULL OR w.created_at < ?4)
	AND (?5 IS NULL OR mk.user_id = ?5)
	AND (?6 OR w.voided_at IS NULL)
	AND (w.created_at, w.id) < (?7, ?8)
ORDER BY w.created_at DESC, w.id DESC
LIMIT ?9;
