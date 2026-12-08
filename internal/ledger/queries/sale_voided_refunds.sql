-- Every refund the sale ?1's latest void voided: those its latest sale.void
-- action records a refund.voided effect for, while the sale is voided and the
-- effect names the version that voided the refund now, so a refund restored
-- since and voided again on its own is left out. Oldest first by created_at
-- then ID, with the version, the highest across the header and every line,
-- removed ones too, and the date. Each comes with every line a void removed,
-- in line order, with the line's item, its quantity and the number of the
-- sale line it names. A refund with no such line comes back as one row whose
-- line columns are NULL.
SELECT r.id,
	max(r.version, coalesce((SELECT max(x.version) FROM refund_lines AS x WHERE x.refund_id = r.id), 0)),
	r.created_at, l.line_no, l.item_id, l.quantity, sl.line_no
FROM system_audit AS e
JOIN refunds AS r ON r.id = e.resource_id AND r.voided_at IS NOT NULL
LEFT JOIN refund_lines AS l ON l.refund_id = r.id AND l.removed_at IS NOT NULL AND l.cause = 'void'
LEFT JOIN sale_lines AS sl ON sl.id = l.sale_line_id
WHERE e.effect = 'refund.voided' AND e.resource = 'refunds'
	AND EXISTS (SELECT 1 FROM sales AS s WHERE s.id = ?1 AND s.voided_at IS NOT NULL)
	AND e.version = max(r.version, coalesce((SELECT max(x.version) FROM refund_lines AS x WHERE x.refund_id = r.id), 0))
	AND e.action_id = (
		SELECT a.id
		FROM action_audit AS a
		WHERE a.resource = 'sales' AND a.resource_id = ?1 AND a.action = 'sale.void'
		ORDER BY a.version DESC
		LIMIT 1
	)
ORDER BY r.created_at, r.id, l.line_no;
