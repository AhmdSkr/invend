-- Every return of the purchase ?1, voided ones too, oldest first by
-- created_at then ID. The lines a return holds are its live ones, or for a
-- voided return those its void removed; they are counted, their units summed
-- and their total worked out at their purchase lines' unit costs. No other
-- cost is read. The version is the highest across the header and every line,
-- removed ones too. mk is the action of version 1, NULL where the audit has
-- none; the user's name is as it is now.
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
WHERE r.purchase_id = ?1
ORDER BY r.created_at, r.id;
