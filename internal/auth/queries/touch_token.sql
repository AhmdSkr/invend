-- Writes only if the last recorded use is old enough, so two requests at once
-- record one use.
UPDATE tokens SET last_used_at = ?
WHERE id = ? AND (last_used_at IS NULL OR last_used_at < ?);
