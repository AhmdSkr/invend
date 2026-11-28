-- The fallback for a page past the end, which has no total of its own: counts
-- what list_purchases.sql lists; see there for ?1 to ?6.
SELECT count(*)
FROM purchases AS p
LEFT JOIN action_audit AS mk ON mk.resource = 'purchases' AND mk.resource_id = p.id AND mk.version = 1
WHERE (?1 IS NULL
		OR lower(p.supplier) LIKE ?1 ESCAPE '\' OR lower(p.reference) LIKE ?1 ESCAPE '\' OR lower(p.note) LIKE ?1 ESCAPE '\'
		OR EXISTS (
			SELECT 1 FROM purchase_lines AS l JOIN items AS i ON i.id = l.item_id
			WHERE l.purchase_id = p.id AND l.removed_at IS NULL
				AND (lower(i.sku) LIKE ?1 ESCAPE '\' OR lower(i.name) LIKE ?1 ESCAPE '\')))
	AND (?2 IS NULL OR EXISTS (
		SELECT 1 FROM purchase_lines AS l
		WHERE l.purchase_id = p.id AND l.removed_at IS NULL AND l.item_id = ?2))
	AND (?3 IS NULL OR p.created_at >= ?3)
	AND (?4 IS NULL OR p.created_at < ?4)
	AND (?5 IS NULL OR mk.user_id = ?5)
	AND (?6 OR p.voided_at IS NULL);
