-- The current version of the sale ?1: the highest across its header and its
-- lines, removed ones too.
SELECT max(s.version, coalesce((SELECT max(l.version) FROM sale_lines AS l WHERE l.sale_id = s.id), 0))
FROM sales AS s
WHERE s.id = ?1;
