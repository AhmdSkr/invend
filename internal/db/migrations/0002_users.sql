-- Other users: deactivating them, and ending sessions when a key changes.
--
-- deactivated_at is Unix milliseconds, NULL while the user is active. Root is
-- never deactivated.
--
-- key_version counts the user's keys. Every key change adds one, and a session
-- works only while it carries its user's current version, so a session begun
-- with an old key stops working even if its row is left behind.

ALTER TABLE users ADD COLUMN deactivated_at INTEGER
	CHECK (deactivated_at IS NULL OR is_root = 0);

ALTER TABLE users ADD COLUMN key_version INTEGER NOT NULL DEFAULT 1
	CHECK (key_version >= 1);

ALTER TABLE sessions ADD COLUMN key_version INTEGER NOT NULL DEFAULT 1;
