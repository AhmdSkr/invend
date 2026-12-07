-- The purchase return with ID ?1, with each of its lines, removed ones too, in
-- line order, and who made it. The header columns repeat on every row, and a
-- return with no lines comes back as one row whose line columns are NULL. One
-- statement, so everything read is from the same moment. A line's cost is its
-- purchase line's unit cost as it is now.
--
-- mk is the action of version 1, NULL where the audit has none; the user's
-- name is as it is now. The return's updated_at is the latest of its header's
-- and its lines', removed ones too.
SELECT r.id, r.purchase_id, r.note, r.voided_at, r.version, r.created_at,
	max(r.updated_at, coalesce((SELECT max(x.updated_at) FROM purchase_return_lines AS x WHERE x.purchase_return_id = r.id), 0)),
	mk.user_id, u.name,
	l.line_no, pl.line_no, l.item_id, l.quantity, pl.unit_cost, l.version, l.removed_at
FROM purchase_returns AS r
LEFT JOIN action_audit AS mk ON mk.resource = 'returns' AND mk.resource_id = r.id AND mk.version = 1
LEFT JOIN users AS u ON u.id = mk.user_id
LEFT JOIN purchase_return_lines AS l ON l.purchase_return_id = r.id
LEFT JOIN purchase_lines AS pl ON pl.id = l.purchase_line_id
WHERE r.id = ?1
ORDER BY l.line_no;
