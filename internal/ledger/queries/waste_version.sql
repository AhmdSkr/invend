-- The current version of the waste ?1: the highest across its header and its
-- lines, removed ones too.
SELECT max(s.version, coalesce((SELECT max(l.version) FROM waste_lines AS l WHERE l.waste_id = s.id), 0))
FROM wastes AS s
WHERE s.id = ?1;
