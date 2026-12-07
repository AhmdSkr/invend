-- Up to ?5 returns after the one made at ?3 with ID ?4 in the order newest
-- first by created_at then ID, with the columns of
-- purchase_returns_of_purchase.sql, described there. ?1 is a purchase ID or
-- NULL for any. ?2 includes voided returns.
SELECT r.id, r.purchase_id, r.note,
	(SELECT count(*) FROM purchase_return_lines AS l
		WHERE l.purchase_return_id = r.id AND (l.removed_at IS NULL OR (r.voided_at IS NOT NULL AND l.cause = 'void'))),
	(SELECT coalesce(sum(l.quantity), 0) FROM purchase_return_lines AS l
		WHERE l.purchase_return_id = r.id AND (l.removed_at IS NULL OR (r.voided_at IS NOT NULL AND l.cause = 'void'))),
	(SELECT coalesce(sum(l.quantity * pl.unit_cost), 0) FROM purchase_return_lines AS l
		JOIN purchase_lines AS pl ON pl.id = l.purchase_line_id
		WHERE l.purchase_return_id = r.id AND (l.removed_at IS NULL OR (r.voided_at IS NOT NULL AND l.cause = 'void'))),
	mk.user_id, u.name, r.created_at, r.voided_at,
	max(r.version, coalesce((SELECT max(x.version) FROM purchase_return_lines AS x WHERE x.purchase_return_id = r.id), 0))
FROM purchase_returns AS r
LEFT JOIN action_audit AS mk ON mk.resource = 'returns' AND mk.resource_id = r.id AND mk.version = 1
LEFT JOIN users AS u ON u.id = mk.user_id
WHERE (?1 IS NULL OR r.purchase_id = ?1)
	AND (?2 OR r.voided_at IS NULL)
	AND (r.created_at, r.id) < (?3, ?4)
ORDER BY r.created_at DESC, r.id DESC
LIMIT ?5;
