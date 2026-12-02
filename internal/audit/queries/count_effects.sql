-- Counts what list_effects.sql lists; see there for the parameters. It returns
-- no row when there is no action ?1.
SELECT (
	SELECT count(*) FROM system_audit
	WHERE action_id = ?1
		AND (?2 IS NULL OR resource = ?2)
		AND (?3 IS NULL OR resource_id = ?3)
)
FROM action_audit
WHERE id = ?1;
