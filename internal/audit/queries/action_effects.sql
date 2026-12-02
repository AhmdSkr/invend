-- The effects of each action whose ID is in the JSON array ?1, in the order
-- they were recorded: the first ?2 of each action, listed, and the first of
-- each other effect name, not listed. Each row carries how many effects its
-- action has in all and how many of them have its name.
SELECT action_id, id, effect, resource, resource_id, version, n <= ?2, total, name_total
FROM (
	SELECT action_id, id, effect, resource, resource_id, version,
		ROW_NUMBER() OVER (PARTITION BY action_id ORDER BY id) AS n,
		ROW_NUMBER() OVER (PARTITION BY action_id, effect ORDER BY id) AS name_n,
		COUNT(*) OVER (PARTITION BY action_id) AS total,
		COUNT(*) OVER (PARTITION BY action_id, effect) AS name_total
	FROM system_audit
	WHERE action_id IN (SELECT value FROM json_each(?1))
)
WHERE n <= ?2 OR name_n = 1
ORDER BY action_id, id;
