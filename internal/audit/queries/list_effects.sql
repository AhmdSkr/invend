-- A page of the effects of action ?1, oldest first. ?2 is a resource and ?3 a
-- resource ID, each NULL for any.
SELECT id, effect, resource, resource_id, version
FROM system_audit
WHERE action_id = ?1
	AND (?2 IS NULL OR resource = ?2)
	AND (?3 IS NULL OR resource_id = ?3)
ORDER BY id
LIMIT ?4 OFFSET ?5;
