-- Deletes tokens revoked or expired at or before the cutoff given, 30 days
-- ago.
DELETE FROM tokens WHERE revoked_at <= ? OR expires_at <= ?;
