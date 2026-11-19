-- Every user, deactivated ones included, by name ignoring case.
SELECT id, name, is_root, created_at, key_issued_at, key_version, deactivated_at, version
FROM users
ORDER BY name COLLATE NOCASE, id;
