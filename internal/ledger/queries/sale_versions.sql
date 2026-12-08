-- A page of the versions of sale ?1, newest first: up to ?3 of them below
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
-- A line's cost is never read out: only whether it differs from the row
-- before.
--
-- The columns are: the version and the sale's current one; the header as
-- held and the one before it; the action that made the version and the one
-- that made version 1, with that user's name as it is now, NULL where none
-- was recorded; the action whose re-costing or refund made the version, its
-- resource, resource ID and version, NULL when none did; the sale or purchase
-- a refund or a return of that action belongs to, and whether the version is
-- a re-costing of a later sale; the line as held and the one
-- before it, its item's SKU, name and unit as they are now; and the stored
-- currency, NULL while none is set.
WITH h AS (
	SELECT client, reference, note, voided_at, version, created_at, updated_at
	FROM sales WHERE id = ?1
	UNION ALL
	SELECT client, reference, note, voided_at, version, created_at, updated_at
	FROM sales_history WHERE id = ?1
),
hx AS (
	SELECT *,
		lead(version) OVER w AS next_version,
		lag(version) OVER w AS prev_version,
		lag(client) OVER w AS prev_client,
		lag(reference) OVER w AS prev_reference,
		lag(note) OVER w AS prev_note,
		lag(voided_at) OVER w AS prev_voided_at
	FROM h
	WINDOW w AS (ORDER BY version)
),
-- Kept line rows have no index by sale, so they are found by the IDs of its
-- lines, which every line keeps.
l AS (
	SELECT id, line_no, item_id, quantity, refunded, unit_price, line_cost, cause, version, removed_at, created_at, updated_at
	FROM sale_lines WHERE sale_id = ?1
	UNION ALL
	SELECT id, line_no, item_id, quantity, refunded, unit_price, line_cost, cause, version, removed_at, created_at, updated_at
	FROM sale_lines_history
	WHERE id IN (SELECT id FROM sale_lines WHERE sale_id = ?1)
),
lx AS (
	SELECT id, line_no, item_id, quantity, refunded, unit_price, cause, version, removed_at, created_at, updated_at,
		lead(version) OVER w AS next_version,
		lag(version) OVER w AS prev_version,
		lag(quantity) OVER w AS prev_quantity,
		lag(refunded) OVER w AS prev_refunded,
		lag(unit_price) OVER w AS prev_unit_price,
		lag(removed_at) OVER w AS prev_removed_at,
		coalesce(line_cost <> lag(line_cost) OVER w, 0) AS is_cost_changed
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
	hx.client, hx.reference, hx.note, hx.voided_at, hx.version, hx.created_at, hx.updated_at,
	hx.prev_version, hx.prev_client, hx.prev_reference, hx.prev_note, hx.prev_voided_at,
	a.user_id, a.via, a.at, a.action, mk.user_id, u.name,
	ra.resource, ra.resource_id, ra.version, ra.user_id, ra.via, ra.at, ra.action,
	coalesce(rf.sale_id, pr.purchase_id), e.effect = 'cost.recosted',
	lx.id, lx.line_no, lx.item_id, lx.quantity, lx.refunded, lx.unit_price, lx.cause, lx.version, lx.removed_at,
	lx.created_at, lx.updated_at,
	lx.prev_version, lx.prev_quantity, lx.prev_refunded, lx.prev_unit_price, lx.prev_removed_at, lx.is_cost_changed,
	i.sku, i.name, i.unit,
	c.code, c.exponent
FROM page
JOIN hx ON hx.version <= page.n AND (hx.next_version IS NULL OR hx.next_version > page.n)
LEFT JOIN lx ON lx.version <= page.n AND (lx.next_version IS NULL OR lx.next_version > page.n)
	AND (lx.removed_at IS NULL OR lx.version = page.n)
LEFT JOIN items AS i ON i.id = lx.item_id
LEFT JOIN action_audit AS a ON a.resource = 'sales' AND a.resource_id = ?1 AND a.version = page.n
LEFT JOIN action_audit AS mk ON mk.resource = 'sales' AND mk.resource_id = ?1 AND mk.version = 1
LEFT JOIN users AS u ON u.id = mk.user_id
LEFT JOIN system_audit AS e ON e.resource = 'sales' AND e.resource_id = ?1 AND e.version = page.n
	AND e.effect IN ('cost.recosted', 'sale.refunded')
LEFT JOIN action_audit AS ra ON ra.id = e.action_id
LEFT JOIN refunds AS rf ON ra.resource = 'refunds' AND rf.id = ra.resource_id
LEFT JOIN purchase_returns AS pr ON ra.resource = 'returns' AND pr.id = ra.resource_id
LEFT JOIN currency AS c ON c.id = 1
ORDER BY page.n DESC, lx.line_no;
