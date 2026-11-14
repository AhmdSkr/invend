-- API tokens: secrets a user makes for programs, each acting as that user.
-- Times are Unix milliseconds; expires_at, last_used_at and revoked_at are
-- NULL for never. A token is stored only as its SHA-256, under a unique index
-- so a lookup is one indexed read.
--
-- Revoked and expired rows are kept for 30 days so their owner can see them,
-- then deleted. A user who has tokens cannot be deleted, so no token loses
-- the record of whose it was.

CREATE TABLE tokens (
	id           INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id      INTEGER NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
	label        TEXT    NOT NULL CHECK (length(label) BETWEEN 1 AND 64),
	scope        TEXT    NOT NULL CHECK (scope IN ('read', 'read-write')),
	hash         BLOB    NOT NULL UNIQUE CHECK (length(hash) = 32),
	created_at   INTEGER NOT NULL,
	expires_at   INTEGER,
	last_used_at INTEGER,
	revoked_at   INTEGER
) STRICT;

-- Lists a user's tokens in ID order: the index carries the ID.
CREATE INDEX tokens_user_id ON tokens (user_id);
