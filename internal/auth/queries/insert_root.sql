INSERT INTO users (name, key_hash, is_root, created_at, key_issued_at)
VALUES (?, ?, 1, ?, ?)
RETURNING id;
