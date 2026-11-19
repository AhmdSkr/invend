-- Writes something the system did because of an action.
INSERT INTO system_audit (action_id, at, effect, resource, resource_id) VALUES (?, ?, ?, ?, ?);
