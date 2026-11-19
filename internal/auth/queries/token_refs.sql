-- The label and owner of the tokens whose IDs are in the JSON array given.
-- Pruned tokens are gone, so they are simply not found.
SELECT id, label, user_id
FROM tokens
WHERE id IN (SELECT value FROM json_each(?));
