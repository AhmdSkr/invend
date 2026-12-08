-- The purchase with ID ?1, with each of its lines, removed ones too, in line
-- order, who made it and who last changed it. The header columns repeat on
-- every row, and a purchase with no lines comes back as one row whose line
-- columns are NULL. One statement, so everything read is from the same
-- moment.
--
-- mk is the action of version 1 and lc the action of the purchase's current
-- version, the highest across its header and its lines. Either is NULL where
-- the audit has no such action. The user's name and each item's SKU, name and unit
-- are as they are now. The purchase's updated_at is the latest of its header's and
-- its lines', removed ones too, as a line edit or a re-cost writes only lines.
--
-- vk is the action that voided the purchase, NULL while it is live or where
-- the audit has none: its purchase.void action at the version of the void.
-- The user's name is as it is now.
SELECT p.id, p.supplier, p.reference, p.note, p.voided_at, p.version, p.created_at,
	max(p.updated_at, coalesce((SELECT max(x.updated_at) FROM purchase_lines AS x WHERE x.purchase_id = p.id), 0)),
	mk.user_id, u.name, lc.user_id, vk.user_id, vu.name,
	l.id, l.line_no, l.item_id, l.quantity, l.returned, l.unit_cost, l.cause, l.version, l.removed_at,
	l.created_at, l.updated_at, i.sku, i.name, i.unit
FROM purchases AS p
LEFT JOIN action_audit AS mk ON mk.resource = 'purchases' AND mk.resource_id = p.id AND mk.version = 1
LEFT JOIN users AS u ON u.id = mk.user_id
LEFT JOIN action_audit AS lc ON lc.resource = 'purchases' AND lc.resource_id = p.id
	AND lc.version = max(p.version, coalesce((SELECT max(x.version) FROM purchase_lines AS x WHERE x.purchase_id = p.id), 0))
LEFT JOIN action_audit AS vk ON p.voided_at IS NOT NULL AND vk.id = (
	SELECT a.id FROM action_audit AS a
	WHERE a.resource = 'purchases' AND a.resource_id = p.id AND a.version = p.version AND a.action = 'purchase.void'
)
LEFT JOIN users AS vu ON vu.id = vk.user_id
LEFT JOIN purchase_lines AS l ON l.purchase_id = p.id
LEFT JOIN items AS i ON i.id = l.item_id
WHERE p.id = ?1
ORDER BY l.line_no;
