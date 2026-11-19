-- Counts what list_actions.sql lists; see there for the parameters.
SELECT count(*) FROM action_audit
WHERE (?1 IS NULL OR user_id = ?1)
	AND (?2 IS NULL OR resource = ?2)
	AND (?3 IS NULL OR resource_id = ?3);
