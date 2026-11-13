UPDATE users SET key_hash = ?, key_issued_at = ?, key_version = key_version + 1
WHERE is_root = 1
RETURNING id;
