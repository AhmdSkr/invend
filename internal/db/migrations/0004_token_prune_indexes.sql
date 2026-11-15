-- Lets the 30-day prune of revoked and expired tokens find them by index
-- instead of reading every token while it holds the write lock. Each index
-- holds only the rows that have the time it covers.

CREATE INDEX tokens_revoked_at ON tokens (revoked_at) WHERE revoked_at IS NOT NULL;

CREATE INDEX tokens_expires_at ON tokens (expires_at) WHERE expires_at IS NOT NULL;
