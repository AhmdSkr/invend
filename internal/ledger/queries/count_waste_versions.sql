-- How many versions waste ?1 has: every version a header or line row of
-- it has, current or kept. No row means there is no such waste.
SELECT (
	SELECT count(*) FROM (
		SELECT w.version
		UNION
		SELECT version FROM wastes_history WHERE id = ?1
		UNION
		SELECT version FROM waste_lines WHERE waste_id = ?1
		UNION
		SELECT version FROM waste_lines_history
		WHERE id IN (SELECT id FROM waste_lines WHERE waste_id = ?1)
	)
)
FROM wastes AS w WHERE w.id = ?1;
