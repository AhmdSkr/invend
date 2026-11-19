-- The current name of each item whose ID is in the JSON array ?1.
SELECT id, name FROM items
WHERE id IN (SELECT value FROM json_each(?1));
