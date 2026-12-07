-- Every refund of the sale ?1, voided ones too, oldest first by created_at
-- then ID. The lines a refund holds are its live ones, or for a voided refund
-- those its void removed; they are counted, their units summed and their
-- total worked out at their sale lines' unit prices. No cost is read. The
-- version is the highest across the header and every line, removed ones too.
-- mk is the action of version 1, NULL where the audit has none; the user's
-- name is as it is now.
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
WHERE r.sale_id = ?1
ORDER BY r.created_at, r.id;
