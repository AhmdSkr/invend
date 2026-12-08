-- Up to ?9 purchases after the one made at ?7 with ID ?8 in the order newest
-- first, filtered as list_purchases.sql, whose ?1 to ?6 are described there.
SELECT p.id, p.supplier, p.reference,
	(SELECT count(*) FROM purchase_lines AS l WHERE l.purchase_id = p.id
		AND (p.voided_at IS NULL AND l.removed_at IS NULL
				OR p.voided_at IS NOT NULL AND l.removed_at IS NOT NULL AND l.version = p.version)),
	(SELECT coalesce(sum(l.quantity * l.unit_cost), 0) FROM purchase_lines AS l
		WHERE l.purchase_id = p.id
			AND (p.voided_at IS NULL AND l.removed_at IS NULL
				OR p.voided_at IS NOT NULL AND l.removed_at IS NOT NULL AND l.version = p.version)),
	(SELECT coalesce(sum(l.returned * l.unit_cost), 0) FROM purchase_lines AS l
		WHERE l.purchase_id = p.id
			AND (p.voided_at IS NULL AND l.removed_at IS NULL
				OR p.voided_at IS NOT NULL AND l.removed_at IS NOT NULL AND l.version = p.version)),
	p.voided_at IS NULL
		AND EXISTS (SELECT 1 FROM purchase_lines AS l WHERE l.purchase_id = p.id AND l.removed_at IS NULL)
		AND NOT EXISTS (SELECT 1 FROM purchase_lines AS l
			WHERE l.purchase_id = p.id AND l.removed_at IS NULL AND l.returned <> l.quantity),
	mk.user_id, u.name, p.created_at, p.voided_at
FROM purchases AS p
LEFT JOIN action_audit AS mk ON mk.resource = 'purchases' AND mk.resource_id = p.id AND mk.version = 1
LEFT JOIN users AS u ON u.id = mk.user_id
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
	AND (?6 OR p.voided_at IS NULL)
	AND (p.created_at, p.id) < (?7, ?8)
ORDER BY p.created_at DESC, p.id DESC
LIMIT ?9;
