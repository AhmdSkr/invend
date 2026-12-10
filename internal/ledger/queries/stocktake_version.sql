-- The current version of the stocktake ?1: the highest across its header and its
-- lines, removed ones too.
SELECT max(s.version, coalesce((SELECT max(l.version) FROM stocktake_lines AS l WHERE l.stocktake_id = s.id), 0))
FROM stocktakes AS s
WHERE s.id = ?1;
