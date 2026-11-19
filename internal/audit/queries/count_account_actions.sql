-- Counts what account_actions.sql lists for user ?1.
SELECT count(*) FROM action_audit
WHERE user_id = ?1
	OR id IN (SELECT action_id FROM action_audit_subjects WHERE user_id = ?1);
