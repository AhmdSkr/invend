-- Revoking again keeps the first time and still counts as a change, so the
-- caller can tell a token that is not the user's from one already revoked.
UPDATE tokens SET revoked_at = coalesce(revoked_at, ?)
WHERE id = ? AND user_id = ?;
