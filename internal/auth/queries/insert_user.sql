INSERT INTO users (name, key_hash, is_root, created_at, key_issued_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?)
RETURNING id, key_version, version;
