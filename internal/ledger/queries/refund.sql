-- The refund with ID ?1, with each of its lines, removed ones too, in line
-- order, and who made it. The header columns repeat on every row, and a
-- refund with no lines comes back as one row whose line columns are NULL. One
-- statement, so everything read is from the same moment. A line's price is
-- its sale line's unit price as it is now; no cost is read.
--
-- mk is the action of version 1, NULL where the audit has none; the user's
-- name is as it is now. The refund's updated_at is the latest of its
-- header's and its lines', removed ones too.
SELECT r.id, r.sale_id, r.note, r.voided_at, r.version, r.created_at,
	max(r.updated_at, coalesce((SELECT max(x.updated_at) FROM refund_lines AS x WHERE x.refund_id = r.id), 0)),
	mk.user_id, u.name,
	l.line_no, sl.line_no, l.item_id, l.quantity, sl.unit_price, l.version, l.removed_at
FROM refunds AS r
LEFT JOIN action_audit AS mk ON mk.resource = 'refunds' AND mk.resource_id = r.id AND mk.version = 1
LEFT JOIN users AS u ON u.id = mk.user_id
LEFT JOIN refund_lines AS l ON l.refund_id = r.id
LEFT JOIN sale_lines AS sl ON sl.id = l.sale_line_id
WHERE r.id = ?1
ORDER BY l.line_no;
