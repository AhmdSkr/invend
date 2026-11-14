INSERT INTO tokens (user_id, label, scope, hash, created_at, expires_at)
VALUES (?, ?, ?, ?, ?, ?)
RETURNING id;
