-- The subjects of the actions whose IDs are in the JSON array ?1.
SELECT action_id, user_id, note FROM action_audit_subjects
WHERE action_id IN (SELECT value FROM json_each(?1))
ORDER BY action_id, user_id;
