-- Counts what list_tokens lists: revoked and expired tokens only until 30 days
-- after that time, the cutoff given.
SELECT count(*)
FROM tokens
WHERE user_id = ?
  AND (revoked_at IS NULL OR revoked_at > ?)
  AND (expires_at IS NULL OR expires_at > ?);
