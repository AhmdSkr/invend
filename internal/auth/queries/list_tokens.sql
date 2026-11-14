-- Revoked and expired tokens are listed only until 30 days after that time,
-- the cutoff given, even if they have not been deleted yet.
SELECT id, user_id, label, scope, created_at, expires_at, last_used_at, revoked_at
FROM tokens
WHERE user_id = ?
  AND (revoked_at IS NULL OR revoked_at > ?)
  AND (expires_at IS NULL OR expires_at > ?)
ORDER BY id
LIMIT ? OFFSET ?;
