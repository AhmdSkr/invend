-- Moves the kept session to the new key version. It must still carry the
-- version before the change: a session another change already ended or moved
-- is not moved, so the caller can refuse.
UPDATE sessions SET key_version = ? WHERE id = ? AND user_id = ? AND key_version = ?;
