SELECT id, name, key_hash, is_root, created_at, key_issued_at
FROM users
WHERE name = ?;
