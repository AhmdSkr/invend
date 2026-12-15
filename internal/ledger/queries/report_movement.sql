-- One row for each item that has a row in the corrected ledger before ?2 and
-- either holds stock at ?1 or has a row from ?1 on, in Unix milliseconds, by
-- name ignoring ASCII case, then ID: the quantity before ?1, the net bought
-- (purchases less returns) and net sold (sales less refunds, negative) and the
-- other changes (waste and stocktakes) of the rows from ?1 up to but not
-- including ?2, and the quantity before ?2. ?3 is a category matched exactly
-- and ?4 a LIKE pattern in lower case (ASCII only) for the SKU or name, each
-- NULL for none.
SELECT i.id, i.sku, i.name,
	coalesce(sum(CASE WHEN c.at < ?1 THEN c.quantity END), 0) AS opening,
	coalesce(sum(CASE WHEN c.at >= ?1 AND c.kind IN ('purchase', 'return') THEN c.quantity END), 0),
	coalesce(sum(CASE WHEN c.at >= ?1 AND c.kind IN ('sale', 'refund') THEN c.quantity END), 0),
	coalesce(sum(CASE WHEN c.at >= ?1 AND c.kind IN ('waste', 'stocktake') THEN c.quantity END), 0),
	sum(c.quantity) AS closing
FROM items AS i
JOIN ledger_corrected AS c ON c.item_id = i.id AND c.at < ?2
WHERE (?3 IS NULL OR i.category = ?3)
	AND (?4 IS NULL OR lower(i.sku) LIKE ?4 ESCAPE '\' OR lower(i.name) LIKE ?4 ESCAPE '\')
GROUP BY i.id
HAVING opening <> 0 OR count(CASE WHEN c.at >= ?1 THEN 1 END) > 0
ORDER BY i.name COLLATE NOCASE, i.id;
