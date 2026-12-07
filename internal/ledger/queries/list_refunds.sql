-- Up to ?5 refunds after the one made at ?3 with ID ?4 in the order newest
-- first by created_at then ID, with the columns of sale_refunds.sql, described
-- there. ?1 is a sale ID or NULL for any. ?2 includes voided refunds.
SELECT r.id, r.sale_id, r.note,
	(SELECT count(*) FROM refund_lines AS l
		WHERE l.refund_id = r.id AND (l.removed_at IS NULL OR (r.voided_at IS NOT NULL AND l.cause = 'void'))),
	(SELECT coalesce(sum(l.quantity), 0) FROM refund_lines AS l
		WHERE l.refund_id = r.id AND (l.removed_at IS NULL OR (r.voided_at IS NOT NULL AND l.cause = 'void'))),
	(SELECT coalesce(sum(l.quantity * sl.unit_price), 0) FROM refund_lines AS l
		JOIN sale_lines AS sl ON sl.id = l.sale_line_id
		WHERE l.refund_id = r.id AND (l.removed_at IS NULL OR (r.voided_at IS NOT NULL AND l.cause = 'void'))),
	mk.user_id, u.name, r.created_at, r.voided_at,
	max(r.version, coalesce((SELECT max(x.version) FROM refund_lines AS x WHERE x.refund_id = r.id), 0))
FROM refunds AS r
LEFT JOIN action_audit AS mk ON mk.resource = 'refunds' AND mk.resource_id = r.id AND mk.version = 1
LEFT JOIN users AS u ON u.id = mk.user_id
WHERE (?1 IS NULL OR r.sale_id = ?1)
	AND (?2 OR r.voided_at IS NULL)
	AND (r.created_at, r.id) < (?3, ?4)
ORDER BY r.created_at DESC, r.id DESC
LIMIT ?5;
