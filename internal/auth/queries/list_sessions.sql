SELECT id, user_id, device, created_at, last_used_at, expires_at
FROM sessions
WHERE user_id = ? AND expires_at > ?
ORDER BY last_used_at DESC, id DESC;
