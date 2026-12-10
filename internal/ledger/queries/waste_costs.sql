-- The wastes whose IDs are in the JSON array ?1, each with when it was made and
-- what its goods cost: the sum of its live lines' stored costs. An ID with no
-- waste has no row.
SELECT w.id, w.created_at, coalesce(sum(l.line_cost), 0)
FROM wastes AS w
LEFT JOIN waste_lines AS l ON l.waste_id = w.id AND l.removed_at IS NULL
WHERE w.id IN (SELECT value FROM json_each(?1))
GROUP BY w.id;
