-- The current names of the users whose IDs are in the JSON array given,
-- deactivated users included.
SELECT id, name
FROM users
WHERE id IN (SELECT value FROM json_each(?));
