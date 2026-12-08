-- The sale with ID ?1, with each of its lines, removed ones too, in line
-- order, who made it and who last changed it. The header columns repeat on
-- every row, and a sale with no lines comes back as one row whose line
-- columns are NULL. One statement, so everything read is from the same
-- moment. A line's cost is never read.
--
-- mk is the action of version 1 and lc the action of the sale's current
-- version, the highest across its header and its lines. Either is NULL where
-- the audit has no such action. The user's name and each item's SKU, name and unit
-- are as they are now. The sale's updated_at is the latest of its header's and
-- its lines', removed ones too, as a line edit or a re-cost writes only lines.
--
-- vk is the action that voided the sale, NULL while it is live or where the
-- audit has none: its sale.void action at the version of the void. The user's
-- name is as it is now.
SELECT s.id, s.client, s.reference, s.note, s.voided_at, s.version, s.created_at,
	max(s.updated_at, coalesce((SELECT max(x.updated_at) FROM sale_lines AS x WHERE x.sale_id = s.id), 0)),
	mk.user_id, u.name, lc.user_id, vk.user_id, vu.name,
	l.id, l.line_no, l.item_id, l.quantity, l.refunded, l.unit_price, l.cause, l.version, l.removed_at,
	l.created_at, l.updated_at, i.sku, i.name, i.unit
FROM sales AS s
LEFT JOIN action_audit AS mk ON mk.resource = 'sales' AND mk.resource_id = s.id AND mk.version = 1
LEFT JOIN users AS u ON u.id = mk.user_id
LEFT JOIN action_audit AS lc ON lc.resource = 'sales' AND lc.resource_id = s.id
	AND lc.version = max(s.version, coalesce((SELECT max(x.version) FROM sale_lines AS x WHERE x.sale_id = s.id), 0))
LEFT JOIN action_audit AS vk ON s.voided_at IS NOT NULL AND vk.id = (
	SELECT a.id FROM action_audit AS a
	WHERE a.resource = 'sales' AND a.resource_id = s.id AND a.version = s.version AND a.action = 'sale.void'
)
LEFT JOIN users AS vu ON vu.id = vk.user_id
LEFT JOIN sale_lines AS l ON l.sale_id = s.id
LEFT JOIN items AS i ON i.id = l.item_id
WHERE s.id = ?1
ORDER BY l.line_no;
