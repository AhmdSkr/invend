-- How many versions stocktake ?1 has: every version a header or line row of
-- it has, current or kept. No row means there is no such stocktake.
SELECT (
	SELECT count(*) FROM (
		SELECT w.version
		UNION
		SELECT version FROM stocktakes_history WHERE id = ?1
		UNION
		SELECT version FROM stocktake_lines WHERE stocktake_id = ?1
		UNION
		SELECT version FROM stocktake_lines_history
		WHERE id IN (SELECT id FROM stocktake_lines WHERE stocktake_id = ?1)
	)
)
FROM stocktakes AS w WHERE w.id = ?1;
