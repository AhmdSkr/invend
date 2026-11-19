-- Reactivating always comes with a new key, so it is one change.
UPDATE users
SET deactivated_at = NULL, key_hash = ?, key_issued_at = ?, key_version = key_version + 1, updated_at = ?
WHERE id = ? AND version = ?;
