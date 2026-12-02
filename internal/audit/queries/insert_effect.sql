-- Writes something the system did because of an action, with the version of
-- the resource it made, or NULL when it made none.
INSERT INTO system_audit (action_id, at, effect, resource, resource_id, version) VALUES (?, ?, ?, ?, ?, ?);
