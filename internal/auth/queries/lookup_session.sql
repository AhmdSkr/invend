-- A session begun with an older key, or whose user is deactivated, matches
-- nothing even while its row is still there.
SELECT u.id, u.name, u.is_root, u.created_at, u.key_issued_at, u.key_version, u.deactivated_at, u.version,
       s.id, s.device, s.created_at, s.last_used_at, s.expires_at
FROM sessions s
JOIN users u ON u.id = s.user_id
WHERE s.token_hash = ? AND s.key_version = u.key_version AND u.deactivated_at IS NULL;
