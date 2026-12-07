-- Every live return of the purchase ?1, oldest first by created_at then ID,
-- with its version, the highest across its header and every line, removed
-- ones too, and the number of each of its live lines, in line order. A live
-- return with no live line comes back as one row whose line number is NULL.
SELECT r.id,
	max(r.version, coalesce((SELECT max(x.version) FROM purchase_return_lines AS x WHERE x.purchase_return_id = r.id), 0)),
	l.line_no
FROM purchase_returns AS r
LEFT JOIN purchase_return_lines AS l ON l.purchase_return_id = r.id AND l.removed_at IS NULL
WHERE r.purchase_id = ?1 AND r.voided_at IS NULL
ORDER BY r.created_at, r.id, l.line_no;
