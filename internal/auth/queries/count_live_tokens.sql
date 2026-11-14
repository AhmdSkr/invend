-- A token is live until it is revoked or reaches its expiry.
SELECT count(*)
FROM tokens
WHERE user_id = ? AND revoked_at IS NULL AND (expires_at IS NULL OR expires_at > ?);
