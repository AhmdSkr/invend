-- The effects of the actions whose IDs are in the JSON array ?1, in the order
-- they were recorded.
SELECT action_id, effect, resource, resource_id FROM system_audit
WHERE action_id IN (SELECT value FROM json_each(?1))
ORDER BY action_id, id;
