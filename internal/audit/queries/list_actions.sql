-- A page of actions, newest first. ?1 is a user ID, ?2 a resource and ?3 a
-- resource ID, each NULL for any.
SELECT id, at, user_id, via, session_id, token_id, token_label, address,
	action, resource, resource_id, version
FROM action_audit
WHERE (?1 IS NULL OR user_id = ?1)
	AND (?2 IS NULL OR resource = ?2)
	AND (?3 IS NULL OR resource_id = ?3)
ORDER BY id DESC
LIMIT ?4 OFFSET ?5;
