-- No line's stored cost is read: a stocktake shows only the cost typed for a line.
-- The stocktake with ID ?1, with each of its lines, removed ones too, in line
-- order, who made it and who last changed it. The header columns repeat on
-- every row, and a stocktake with no lines comes back as one row whose line
-- columns are NULL. One statement, so everything read is from the same
-- moment.
--
-- mk is the action of version 1 and lc the action of the stocktake's current
-- version, the highest across its header and its lines. Either is NULL where
-- the audit has no such action. The user's name and each item's SKU, name and
-- unit are as they are now. The stocktake's updated_at is the latest of its
-- header's and its lines', removed ones too, as a line edit or a re-cost
-- writes only lines.
--
-- vk is the action that voided the stocktake, NULL while it is live or where the
-- audit has none: its stocktake.void action at the version of the void. The
-- user's name is as it is now. The header's own version is the column after
-- the highest one, so the code can tell the lines a void removed.
SELECT w.id, w.note, w.voided_at, max(w.version, coalesce((SELECT max(x.version) FROM stocktake_lines AS x WHERE x.stocktake_id = w.id), 0)),
	w.created_at,
	max(w.updated_at, coalesce((SELECT max(x.updated_at) FROM stocktake_lines AS x WHERE x.stocktake_id = w.id), 0)),
	mk.user_id, u.name, lc.user_id, vk.user_id, vu.name, w.version,
	l.id, l.line_no, l.item_id, l.expected, l.counted, l.unit_cost, l.cause, l.version, l.removed_at,
	l.created_at, l.updated_at, i.sku, i.name, i.unit
FROM stocktakes AS w
LEFT JOIN action_audit AS mk ON mk.resource = 'stocktakes' AND mk.resource_id = w.id AND mk.version = 1
LEFT JOIN users AS u ON u.id = mk.user_id
LEFT JOIN action_audit AS lc ON lc.resource = 'stocktakes' AND lc.resource_id = w.id
	AND lc.version = max(w.version, coalesce((SELECT max(x.version) FROM stocktake_lines AS x WHERE x.stocktake_id = w.id), 0))
LEFT JOIN action_audit AS vk ON w.voided_at IS NOT NULL AND vk.id = (
	SELECT a.id FROM action_audit AS a
	WHERE a.resource = 'stocktakes' AND a.resource_id = w.id AND a.version = w.version AND a.action = 'stocktake.void'
)
LEFT JOIN users AS vu ON vu.id = vk.user_id
LEFT JOIN stocktake_lines AS l ON l.stocktake_id = w.id
LEFT JOIN items AS i ON i.id = l.item_id
WHERE w.id = ?1
ORDER BY l.line_no;
