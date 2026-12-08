-- The purchase return with ID ?1, with each of its lines, removed ones too, in
-- line order, and who made it. The header columns repeat on every row, and a
-- return with no lines comes back as one row whose line columns are NULL. One
-- statement, so everything read is from the same moment. A line's cost is its
-- purchase line's unit cost as it is now.
--
-- mk is the action of version 1, NULL where the audit has none; the user's
-- name is as it is now. The return's updated_at is the latest of its header's
-- and its lines', removed ones too.
--
-- vk is the action that voided the return, NULL while it is live or where the
-- audit has none: its own return.void action at the version of the void or,
-- for a return voided with its purchase, the purchase's void action that its
-- return.voided effect names. The user's name is as it is now.
SELECT r.id, r.purchase_id, r.note, r.voided_at, r.version, r.created_at,
	max(r.updated_at, coalesce((SELECT max(x.updated_at) FROM purchase_return_lines AS x WHERE x.purchase_return_id = r.id), 0)),
	mk.user_id, u.name, vk.user_id, vu.name,
	l.line_no, pl.line_no, l.item_id, l.quantity, pl.unit_cost, l.version, l.removed_at
FROM purchase_returns AS r
LEFT JOIN action_audit AS mk ON mk.resource = 'returns' AND mk.resource_id = r.id AND mk.version = 1
LEFT JOIN users AS u ON u.id = mk.user_id
LEFT JOIN action_audit AS vk ON r.voided_at IS NOT NULL AND vk.id = coalesce(
	(SELECT a.id FROM action_audit AS a
		WHERE a.resource = 'returns' AND a.resource_id = r.id AND a.version = r.version AND a.action = 'return.void'),
	(SELECT e.action_id FROM system_audit AS e
		WHERE e.effect = 'return.voided' AND e.resource = 'returns' AND e.resource_id = r.id AND e.version = r.version)
)
LEFT JOIN users AS vu ON vu.id = vk.user_id
LEFT JOIN purchase_return_lines AS l ON l.purchase_return_id = r.id
LEFT JOIN purchase_lines AS pl ON pl.id = l.purchase_line_id
WHERE r.id = ?1
ORDER BY l.line_no;
