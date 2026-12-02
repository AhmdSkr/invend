-- The sales whose IDs are in the JSON array ?1, each with when it was made and
-- what its goods cost: the sum of its live lines' stored costs. An ID with no
-- sale has no row.
SELECT s.id, s.created_at, coalesce(sum(l.line_cost), 0)
FROM sales AS s
LEFT JOIN sale_lines AS l ON l.sale_id = s.id AND l.removed_at IS NULL
WHERE s.id IN (SELECT value FROM json_each(?1))
GROUP BY s.id;
