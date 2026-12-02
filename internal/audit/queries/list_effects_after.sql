-- Up to ?5 effects of action ?1 with an ID above ?4, or from the oldest when ?4
-- is 0, oldest first, filtered as list_effects.sql.
SELECT id, effect, resource, resource_id, version
FROM system_audit
WHERE action_id = ?1
	AND (?2 IS NULL OR resource = ?2)
	AND (?3 IS NULL OR resource_id = ?3)
	AND id > ?4
ORDER BY id
LIMIT ?5;
