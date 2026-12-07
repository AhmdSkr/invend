-- How many versions return ?1 has: every version a header or line row of it
-- has, current or kept. No row means there is no such return.
SELECT (
	SELECT count(*) FROM (
		SELECT r.version
		UNION
		SELECT version FROM purchase_returns_history WHERE id = ?1
		UNION
		SELECT version FROM purchase_return_lines WHERE purchase_return_id = ?1
		UNION
		SELECT version FROM purchase_return_lines_history
		WHERE id IN (SELECT id FROM purchase_return_lines WHERE purchase_return_id = ?1)
	)
)
FROM purchase_returns AS r WHERE r.id = ?1;
