SELECT s.id, s.user_id, s.device, s.created_at, s.last_used_at, s.expires_at,
       u.name, u.is_root, u.created_at, u.key_issued_at
FROM sessions s
JOIN users u ON u.id = s.user_id
WHERE s.token_hash = ?;
