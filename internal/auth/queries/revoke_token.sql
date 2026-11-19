-- Changes nothing for a token already revoked, so the first time is kept and
-- the caller sees no row changed.
UPDATE tokens SET revoked_at = ?
WHERE id = ? AND user_id = ? AND revoked_at IS NULL;
