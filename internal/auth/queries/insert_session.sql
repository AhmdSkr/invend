INSERT INTO sessions (token_hash, user_id, device, created_at, last_used_at, expires_at)
VALUES (?, ?, ?, ?, ?, ?)
RETURNING id;
