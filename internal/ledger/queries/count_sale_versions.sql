-- How many versions sale ?1 has: every version a header or line row of
-- it has, current or kept. No row means there is no such sale.
SELECT (
	SELECT count(*) FROM (
		SELECT s.version
		UNION
		SELECT version FROM sales_history WHERE id = ?1
		UNION
		SELECT version FROM sale_lines WHERE sale_id = ?1
		UNION
		SELECT version FROM sale_lines_history
		WHERE id IN (SELECT id FROM sale_lines WHERE sale_id = ?1)
	)
)
FROM sales AS s WHERE s.id = ?1;
