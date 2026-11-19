UPDATE users
SET key_hash = ?, key_issued_at = ?, key_version = key_version + 1, updated_at = ?
WHERE id = ? AND version = ?;
