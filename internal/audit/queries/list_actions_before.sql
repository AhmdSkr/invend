-- Up to ?5 actions with an ID below ?4, or from the newest when ?4 is 0,
-- newest first, filtered as list_actions.sql.
SELECT id, at, user_id, via, session_id, token_id, token_label, address,
	action, resource, resource_id, version
FROM action_audit
WHERE (?1 IS NULL OR user_id = ?1)
	AND (?2 IS NULL OR resource = ?2)
	AND (?3 IS NULL OR resource_id = ?3)
	AND (?4 = 0 OR id < ?4)
ORDER BY id DESC
LIMIT ?5;
