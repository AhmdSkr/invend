-- A page of the versions of stocktake ?1, newest first: up to ?3 of them below
-- version ?2, or from the newest when ?2 is 0, after skipping ?4. A version
-- writes only the rows it changes, so version n holds, of the header and of
-- each line number, the row of the highest version up to n. Its versions are
-- every version a header or line row has, current or kept.
--
-- Each version comes as one row for each line it holds, in line order, with
-- the header columns repeated: its live lines and the lines it removed; a line
-- removed before it is left out. A version with no such line comes as one row
-- whose line columns are NULL. Each header and line row comes with the row
-- before it, NULL for the first, so a row of version n shows what n changed.
-- A stocktake shows no cost, so no line's stored cost is read: each line comes
-- with its expected and counted numbers and its typed unit cost, and with the
-- counted number and the unit cost of the row before it.
--
-- The columns are: the version and the stocktake's current one; the header as
-- held and the one before it; the action that made the version and the one
-- that made version 1, with that user's name as it is now, NULL where none
-- was recorded; the action whose re-costing made the version, its resource,
-- resource ID and version, NULL when none did; whether the version is such a
-- re-costing; the line as held and the one before it, its item's SKU, name
-- and unit as they are now; and the stored currency, NULL while none is set.
WITH h AS (
	SELECT note, voided_at, version, created_at, updated_at
	FROM stocktakes WHERE id = ?1
	UNION ALL
	SELECT note, voided_at, version, created_at, updated_at
	FROM stocktakes_history WHERE id = ?1
),
hx AS (
	SELECT *,
		lead(version) OVER w AS next_version,
		lag(version) OVER w AS prev_version,
		lag(note) OVER w AS prev_note,
		lag(voided_at) OVER w AS prev_voided_at
	FROM h
	WINDOW w AS (ORDER BY version)
),
-- Kept line rows have no index by stocktake, so they are found by the IDs of
-- its lines, which every line keeps.
l AS (
	SELECT id, line_no, item_id, expected, counted, unit_cost, cause, version, removed_at, created_at, updated_at
	FROM stocktake_lines WHERE stocktake_id = ?1
	UNION ALL
	SELECT id, line_no, item_id, expected, counted, unit_cost, cause, version, removed_at, created_at, updated_at
	FROM stocktake_lines_history
	WHERE id IN (SELECT id FROM stocktake_lines WHERE stocktake_id = ?1)
),
lx AS (
	SELECT id, line_no, item_id, expected, counted, unit_cost, cause, version, removed_at, created_at, updated_at,
		lead(version) OVER w AS next_version,
		lag(version) OVER w AS prev_version,
		lag(counted) OVER w AS prev_counted,
		lag(unit_cost) OVER w AS prev_unit_cost,
		lag(removed_at) OVER w AS prev_removed_at
	FROM l
	WINDOW w AS (PARTITION BY line_no ORDER BY version)
),
versions AS (
	SELECT version FROM h
	UNION
	SELECT version FROM l
),
page AS (
	SELECT version AS n FROM versions
	WHERE ?2 = 0 OR version < ?2
	ORDER BY version DESC
	LIMIT ?3 OFFSET ?4
)
SELECT page.n, (SELECT max(version) FROM versions),
	hx.note, hx.voided_at, hx.version, hx.created_at, hx.updated_at,
	hx.prev_version, hx.prev_note, hx.prev_voided_at,
	a.user_id, a.via, a.at, a.action, mk.user_id, u.name,
	ra.resource, ra.resource_id, ra.version, ra.user_id, ra.via, ra.at, ra.action,
	e.effect = 'cost.recosted',
	lx.id, lx.line_no, lx.item_id, lx.expected, lx.counted, lx.unit_cost, lx.cause, lx.version, lx.removed_at,
	lx.created_at, lx.updated_at,
	lx.prev_version, lx.prev_counted, lx.prev_unit_cost, lx.prev_removed_at,
	i.sku, i.name, i.unit,
	c.code, c.exponent
FROM page
JOIN hx ON hx.version <= page.n AND (hx.next_version IS NULL OR hx.next_version > page.n)
LEFT JOIN lx ON lx.version <= page.n AND (lx.next_version IS NULL OR lx.next_version > page.n)
	AND (lx.removed_at IS NULL OR lx.version = page.n)
LEFT JOIN items AS i ON i.id = lx.item_id
LEFT JOIN action_audit AS a ON a.resource = 'stocktakes' AND a.resource_id = ?1 AND a.version = page.n
LEFT JOIN action_audit AS mk ON mk.resource = 'stocktakes' AND mk.resource_id = ?1 AND mk.version = 1
LEFT JOIN users AS u ON u.id = mk.user_id
LEFT JOIN system_audit AS e ON e.resource = 'stocktakes' AND e.resource_id = ?1 AND e.version = page.n
	AND e.effect = 'cost.recosted'
LEFT JOIN action_audit AS ra ON ra.id = e.action_id
LEFT JOIN currency AS c ON c.id = 1
ORDER BY page.n DESC, lx.line_no;
