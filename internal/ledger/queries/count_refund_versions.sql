-- How many versions refund ?1 has: every version a header or line row of
-- it has, current or kept. No row means there is no such refund.
SELECT (
	SELECT count(*) FROM (
		SELECT r.version
		UNION
		SELECT version FROM refunds_history WHERE id = ?1
		UNION
		SELECT version FROM refund_lines WHERE refund_id = ?1
		UNION
		SELECT version FROM refund_lines_history
		WHERE id IN (SELECT id FROM refund_lines WHERE refund_id = ?1)
	)
)
FROM refunds AS r WHERE r.id = ?1;
