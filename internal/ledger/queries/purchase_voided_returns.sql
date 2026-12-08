-- Every return the purchase ?1's latest void voided: those its latest
-- purchase.void action records a return.voided effect for, while the purchase
-- is voided and the effect names the version that voided the return now, so a
-- return restored since and voided again on its own is left out. Oldest first
-- by created_at then ID, with the version, the highest across the header and
-- every line, removed ones too, and the number of each line a void removed,
-- in line order. A return with no such line comes back as one row whose line
-- number is NULL.
SELECT r.id,
	max(r.version, coalesce((SELECT max(x.version) FROM purchase_return_lines AS x WHERE x.purchase_return_id = r.id), 0)),
	l.line_no
FROM system_audit AS e
JOIN purchase_returns AS r ON r.id = e.resource_id AND r.voided_at IS NOT NULL
LEFT JOIN purchase_return_lines AS l ON l.purchase_return_id = r.id AND l.removed_at IS NOT NULL AND l.cause = 'void'
WHERE e.effect = 'return.voided' AND e.resource = 'returns'
	AND EXISTS (SELECT 1 FROM purchases AS p WHERE p.id = ?1 AND p.voided_at IS NOT NULL)
	AND e.version = max(r.version, coalesce((SELECT max(x.version) FROM purchase_return_lines AS x WHERE x.purchase_return_id = r.id), 0))
	AND e.action_id = (
		SELECT a.id
		FROM action_audit AS a
		WHERE a.resource = 'purchases' AND a.resource_id = ?1 AND a.action = 'purchase.void'
		ORDER BY a.version DESC
		LIMIT 1
	)
ORDER BY r.created_at, r.id, l.line_no;
