SELECT id, name, is_root, created_at, key_issued_at, key_version, deactivated_at, version
FROM users
WHERE id > ?
ORDER BY id
LIMIT ?;
