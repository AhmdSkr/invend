-- Keeps a key with its user, the request hash, the resource and the ID of what
-- the request made.
INSERT INTO idempotency (user_id, key, request_hash, resource, resource_id) VALUES (?, ?, ?, ?, ?);
