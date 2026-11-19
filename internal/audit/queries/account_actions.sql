-- A page of the actions user ?1 took or is a subject of, newest first.
SELECT id, at, user_id, via, session_id, token_id, token_label, address,
	action, resource, resource_id, version
FROM action_audit
WHERE user_id = ?1
	OR id IN (SELECT action_id FROM action_audit_subjects WHERE user_id = ?1)
ORDER BY id DESC
LIMIT ?2 OFFSET ?3;
