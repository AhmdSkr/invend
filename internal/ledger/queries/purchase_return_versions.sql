-- A page of the versions of return ?1, newest first: up to ?3 of them below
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
-- A line's cost is its purchase line's unit cost as it is now; no other cost
-- is read.
--
-- The columns are: the version and the return's current one; the header as
-- held, with its purchase, and the one before it; the action that made the
-- version and the one that made version 1, with that user's name as it is
-- now, NULL where none was recorded; the action of the purchase's void or
-- restore that made the version, its resource, resource ID and version, NULL
-- when none did; and the line as held and the one before it, its purchase
-- line's number and unit cost, and its item's SKU and name as they are now.
WITH h AS (
	SELECT purchase_id, note, voided_at, version, created_at, updated_at
	FROM purchase_returns WHERE id = ?1
	UNION ALL
	SELECT purchase_id, note, voided_at, version, created_at, updated_at
	FROM purchase_returns_history WHERE id = ?1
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
-- Kept line rows have no index by return, so they are found by the IDs of
-- its lines, which every line keeps.
l AS (
	SELECT id, line_no, purchase_line_id, item_id, quantity, version, removed_at, created_at, updated_at
	FROM purchase_return_lines WHERE purchase_return_id = ?1
	UNION ALL
	SELECT id, line_no, purchase_line_id, item_id, quantity, version, removed_at, created_at, updated_at
	FROM purchase_return_lines_history
	WHERE id IN (SELECT id FROM purchase_return_lines WHERE purchase_return_id = ?1)
),
lx AS (
	SELECT *,
		lead(version) OVER w AS next_version,
		lag(version) OVER w AS prev_version,
		lag(quantity) OVER w AS prev_quantity,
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
	hx.purchase_id, hx.note, hx.voided_at, hx.version, hx.created_at, hx.updated_at,
	hx.prev_version, hx.prev_note, hx.prev_voided_at,
	a.user_id, a.via, a.at, a.action, mk.user_id, u.name,
	pa.resource, pa.resource_id, pa.version, pa.user_id, pa.via, pa.at, pa.action,
	lx.line_no, pl.line_no, lx.item_id, lx.quantity, pl.unit_cost, lx.version, lx.removed_at,
	lx.updated_at, lx.prev_version, lx.prev_quantity, lx.prev_removed_at,
	i.sku, i.name
FROM page
JOIN hx ON hx.version <= page.n AND (hx.next_version IS NULL OR hx.next_version > page.n)
LEFT JOIN lx ON lx.version <= page.n AND (lx.next_version IS NULL OR lx.next_version > page.n)
	AND (lx.removed_at IS NULL OR lx.version = page.n)
LEFT JOIN purchase_lines AS pl ON pl.id = lx.purchase_line_id
LEFT JOIN items AS i ON i.id = lx.item_id
LEFT JOIN action_audit AS a ON a.resource = 'returns' AND a.resource_id = ?1 AND a.version = page.n
LEFT JOIN action_audit AS mk ON mk.resource = 'returns' AND mk.resource_id = ?1 AND mk.version = 1
LEFT JOIN users AS u ON u.id = mk.user_id
LEFT JOIN system_audit AS e ON e.resource = 'returns' AND e.resource_id = ?1 AND e.version = page.n
	AND e.effect IN ('return.voided', 'return.restored')
LEFT JOIN action_audit AS pa ON pa.id = e.action_id
ORDER BY page.n DESC, lx.line_no;
