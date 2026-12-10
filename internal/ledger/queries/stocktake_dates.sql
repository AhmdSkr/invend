-- The stocktakes whose IDs are in the JSON array ?1, each with when it was
-- made. An ID with no stocktake has no row.
SELECT id, created_at
FROM stocktakes
WHERE id IN (SELECT value FROM json_each(?1));
