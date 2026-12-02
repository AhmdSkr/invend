-- How many versions purchase ?1 has: every version a header or line row of
-- it has, current or kept. No row means there is no such purchase.
SELECT (
	SELECT count(*) FROM (
		SELECT p.version
		UNION
		SELECT version FROM purchases_history WHERE id = ?1
		UNION
		SELECT version FROM purchase_lines WHERE purchase_id = ?1
		UNION
		SELECT version FROM purchase_lines_history
		WHERE id IN (SELECT id FROM purchase_lines WHERE purchase_id = ?1)
	)
)
FROM purchases AS p WHERE p.id = ?1;
