-- Inserts nothing unless the user is active and still at the key version that
-- was checked at sign-in.
INSERT INTO sessions (token_hash, user_id, device, created_at, last_used_at, expires_at, key_version)
SELECT ?, id, ?, ?, ?, ?, key_version
FROM users
WHERE id = ? AND key_version = ? AND deactivated_at IS NULL
RETURNING id;
