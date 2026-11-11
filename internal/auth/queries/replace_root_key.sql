UPDATE users SET key_hash = ?, key_issued_at = ?
WHERE is_root = 1
RETURNING id;
