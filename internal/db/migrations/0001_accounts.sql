-- Accounts and their sign-in sessions. Times are Unix milliseconds. Keys and
-- session tokens are stored only as their SHA-256.
--
-- IDs are AUTOINCREMENT so a deleted row's ID is never handed out again: an
-- old link or log line naming it must not come to mean someone else's.

CREATE TABLE users (
	id            INTEGER PRIMARY KEY AUTOINCREMENT,
	-- The full rule (letters, digits, . _ -) is checked in Go; NOCASE makes
	-- names unique ignoring case while keeping them as typed.
	name          TEXT    NOT NULL UNIQUE COLLATE NOCASE CHECK (length(name) BETWEEN 1 AND 32),
	key_hash      BLOB    NOT NULL UNIQUE CHECK (length(key_hash) = 32),
	is_root       INTEGER NOT NULL CHECK (is_root IN (0, 1)),
	created_at    INTEGER NOT NULL,
	key_issued_at INTEGER NOT NULL
) STRICT;

-- At most one root account.
CREATE UNIQUE INDEX users_one_root ON users (is_root) WHERE is_root = 1;

CREATE TABLE sessions (
	id           INTEGER PRIMARY KEY AUTOINCREMENT,
	token_hash   BLOB    NOT NULL UNIQUE CHECK (length(token_hash) = 32),
	user_id      INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
	device       TEXT    NOT NULL,
	created_at   INTEGER NOT NULL,
	last_used_at INTEGER NOT NULL,
	expires_at   INTEGER NOT NULL
) STRICT;

CREATE INDEX sessions_user_id ON sessions (user_id);
CREATE INDEX sessions_expires_at ON sessions (expires_at);
