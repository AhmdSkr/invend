-- The stored request hash, resource and resource ID of the key ? of user ?, if
-- the key was used.
SELECT request_hash, resource, resource_id FROM idempotency WHERE user_id = ? AND key = ?;
