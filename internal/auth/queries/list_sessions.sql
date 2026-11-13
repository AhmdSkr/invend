SELECT s.id, s.user_id, s.device, s.created_at, s.last_used_at, s.expires_at
FROM sessions s
JOIN users u ON u.id = s.user_id
WHERE s.user_id = ? AND s.expires_at > ? AND s.key_version = u.key_version AND u.deactivated_at IS NULL
ORDER BY s.last_used_at DESC, s.id DESC;
