-- History that is kept rather than overwritten. Images come first: each
-- image is a row of its own that is never changed, and an item points at its
-- current one.

ALTER TABLE items ADD COLUMN image_id INTEGER REFERENCES images (id) ON DELETE RESTRICT;

-- sha256 is the digest of bytes, or empty for an image carried over from
-- before digests were kept. Times are Unix milliseconds.
CREATE TABLE images (
	id         INTEGER PRIMARY KEY,
	sha256     BLOB    NOT NULL CHECK (length(sha256) IN (0, 32)),
	type       TEXT    NOT NULL CHECK (type IN ('image/png', 'image/jpeg', 'image/webp')),
	bytes      BLOB    NOT NULL CHECK (length(bytes) BETWEEN 1 AND 512000),
	created_at INTEGER NOT NULL
) STRICT;

-- Only real digests are unique: carried-over images all have an empty one.
CREATE UNIQUE INDEX images_sha256 ON images (sha256) WHERE length(sha256) > 0;

-- Each carried-over image keeps its item's ID, so the item's image_id is its own ID.
INSERT INTO images (id, sha256, type, bytes, created_at)
SELECT item_id, x'', type, bytes, CAST(strftime('%s', 'now') AS INTEGER) * 1000
FROM item_images;

UPDATE items SET image_id = id WHERE id IN (SELECT item_id FROM item_images);

DROP TABLE item_images;

CREATE TRIGGER images_never_updated
BEFORE UPDATE ON images
BEGIN
	SELECT RAISE(ABORT, 'images are never changed; store a new one instead');
END;

CREATE TRIGGER images_never_deleted
BEFORE DELETE ON images
BEGIN
	SELECT RAISE(ABORT, 'images are never deleted');
END;

-- Every version an item has had. The database raises an item's version and
-- keeps the row it replaces, so no code path can forget to. tags holds the
-- item's tags then, in the order tags are listed, joined by commas.
CREATE TABLE items_history (
	history_id    INTEGER PRIMARY KEY AUTOINCREMENT,
	id            INTEGER NOT NULL,
	sku           TEXT    NOT NULL,
	name          TEXT    NOT NULL,
	description   TEXT,
	unit          TEXT,
	category      TEXT,
	selling_price INTEGER,
	image_id      INTEGER,
	version       INTEGER NOT NULL,
	archived_at   INTEGER,
	created_at    INTEGER NOT NULL,
	updated_at    INTEGER NOT NULL,
	tags          TEXT    NOT NULL,
	UNIQUE (id, version)
) STRICT;

CREATE TRIGGER items_history_never_updated
BEFORE UPDATE ON items_history
BEGIN
	SELECT RAISE(ABORT, 'item history is never changed');
END;

CREATE TRIGGER items_history_never_deleted
BEFORE DELETE ON items_history
BEGIN
	SELECT RAISE(ABORT, 'item history is never deleted');
END;

-- A comma would make the joined tags ambiguous. The tag rules have always
-- refused one, so this stops only a database written around them, naming the
-- item (the JSON path error quotes the text it cannot read).
SELECT json_extract('{}', 'item ' || items.id || ' (' || items.sku || ') has a tag with a comma')
FROM item_tags JOIN items ON items.id = item_tags.item_id
WHERE instr(item_tags.tag, ',') > 0
LIMIT 1;

-- An update that leaves the version alone is a new version: keep the old row
-- and raise the version. The WHEN stops the raise from firing this again.
CREATE TRIGGER items_keep_version
AFTER UPDATE ON items
WHEN NEW.version = OLD.version
BEGIN
	INSERT INTO items_history (
		id, sku, name, description, unit, category, selling_price, image_id,
		version, archived_at, created_at, updated_at, tags
	)
	VALUES (
		OLD.id, OLD.sku, OLD.name, OLD.description, OLD.unit, OLD.category, OLD.selling_price, OLD.image_id,
		OLD.version, OLD.archived_at, OLD.created_at, OLD.updated_at,
		(SELECT coalesce(group_concat(tag, ','), '')
		FROM (SELECT tag FROM item_tags WHERE item_id = OLD.id ORDER BY tag))
	);
	UPDATE items SET version = OLD.version + 1 WHERE id = OLD.id;
END;

-- Users keep every version too. updated_at is Unix milliseconds. Both columns
-- are filled in for existing users before the trigger below exists, so this
-- backfill is not itself a change.
ALTER TABLE users ADD COLUMN version INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1);

ALTER TABLE users ADD COLUMN updated_at INTEGER NOT NULL DEFAULT 0;

UPDATE users SET updated_at = max(created_at, key_issued_at, coalesce(deactivated_at, 0));

-- Every version a user has had, but never the key hash: the key's own record
-- is key_issued_at and key_version.
CREATE TABLE users_history (
	history_id     INTEGER PRIMARY KEY AUTOINCREMENT,
	id             INTEGER NOT NULL,
	name           TEXT    NOT NULL,
	is_root        INTEGER NOT NULL,
	created_at     INTEGER NOT NULL,
	key_issued_at  INTEGER NOT NULL,
	deactivated_at INTEGER,
	key_version    INTEGER NOT NULL,
	version        INTEGER NOT NULL,
	updated_at     INTEGER NOT NULL,
	UNIQUE (id, version)
) STRICT;

CREATE TRIGGER users_history_never_updated
BEFORE UPDATE ON users_history
BEGIN
	SELECT RAISE(ABORT, 'user history is never changed');
END;

CREATE TRIGGER users_history_never_deleted
BEFORE DELETE ON users_history
BEGIN
	SELECT RAISE(ABORT, 'user history is never deleted');
END;

-- As for items: an update that leaves the version alone is a new version.
CREATE TRIGGER users_keep_version
AFTER UPDATE ON users
WHEN NEW.version = OLD.version
BEGIN
	INSERT INTO users_history (
		id, name, is_root, created_at, key_issued_at, deactivated_at, key_version, version, updated_at
	)
	VALUES (
		OLD.id, OLD.name, OLD.is_root, OLD.created_at, OLD.key_issued_at, OLD.deactivated_at, OLD.key_version,
		OLD.version, OLD.updated_at
	);
	UPDATE users SET version = OLD.version + 1 WHERE id = OLD.id;
END;

-- The currency keeps every version too. updated_at is Unix milliseconds and
-- is filled in for the existing currency before the trigger below exists, so
-- this is not itself a change.
ALTER TABLE currency ADD COLUMN updated_at INTEGER NOT NULL DEFAULT 0;

UPDATE currency SET updated_at = CAST(strftime('%s', 'now') AS INTEGER) * 1000;

CREATE TABLE currency_history (
	history_id INTEGER PRIMARY KEY AUTOINCREMENT,
	id         INTEGER NOT NULL,
	code       TEXT    NOT NULL,
	exponent   INTEGER NOT NULL,
	symbol     TEXT    NOT NULL,
	version    INTEGER NOT NULL,
	updated_at INTEGER NOT NULL,
	UNIQUE (id, version)
) STRICT;

CREATE TRIGGER currency_history_never_updated
BEFORE UPDATE ON currency_history
BEGIN
	SELECT RAISE(ABORT, 'currency history is never changed');
END;

CREATE TRIGGER currency_history_never_deleted
BEFORE DELETE ON currency_history
BEGIN
	SELECT RAISE(ABORT, 'currency history is never deleted');
END;

-- As for items: an update that leaves the version alone is a new version.
CREATE TRIGGER currency_keep_version
AFTER UPDATE ON currency
WHEN NEW.version = OLD.version
BEGIN
	INSERT INTO currency_history (id, code, exponent, symbol, version, updated_at)
	VALUES (OLD.id, OLD.code, OLD.exponent, OLD.symbol, OLD.version, OLD.updated_at);
	UPDATE currency SET version = OLD.version + 1 WHERE id = OLD.id;
END;

-- Who did what. Every action a person takes is one row here, with the user
-- and how they were signed in. IDs are AUTOINCREMENT so one is never reused.
-- Session, token and resource IDs have no foreign keys: pruning sessions and
-- tokens must not be blocked by, or erase, the record of what they did.
-- token_label is the label the token had then. address is NULL when unknown,
-- and is never kept for the command line. version is the version the action
-- raised, or NULL when it raised none. Nothing here holds a key, token, hash,
-- setup code or cookie.
CREATE TABLE action_audit (
	id          INTEGER PRIMARY KEY AUTOINCREMENT,
	at          INTEGER NOT NULL,
	user_id     INTEGER NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
	via         TEXT    NOT NULL CHECK (via IN ('session', 'token', 'cli', 'setup')),
	session_id  INTEGER,
	token_id    INTEGER,
	token_label TEXT    CHECK (token_label IS NULL OR length(token_label) BETWEEN 1 AND 64),
	address     TEXT    CHECK (address IS NULL OR length(address) > 0),
	action      TEXT    NOT NULL CHECK (length(action) > 0),
	resource    TEXT    NOT NULL CHECK (length(resource) > 0),
	resource_id INTEGER NOT NULL,
	version     INTEGER CHECK (version IS NULL OR version >= 1),
	CHECK (via <> 'session' OR (session_id IS NOT NULL AND token_id IS NULL AND token_label IS NULL)),
	CHECK (via <> 'token' OR (token_id IS NOT NULL AND token_label IS NOT NULL AND session_id IS NULL)),
	CHECK (via <> 'cli' OR (session_id IS NULL AND token_id IS NULL AND token_label IS NULL AND address IS NULL)),
	-- The session a setup opens.
	CHECK (via <> 'setup' OR (session_id IS NOT NULL AND token_id IS NULL AND token_label IS NULL))
) STRICT;

CREATE INDEX action_audit_user_id ON action_audit (user_id);

CREATE INDEX action_audit_resource ON action_audit (resource, resource_id);

-- A version has at most one action. Actions that raised none are many.
CREATE UNIQUE INDEX action_audit_version ON action_audit (resource, resource_id, version)
WHERE version IS NOT NULL;

-- What the system did because of an action, such as ending the sessions of a
-- user who was deactivated.
CREATE TABLE system_audit (
	id          INTEGER PRIMARY KEY AUTOINCREMENT,
	action_id   INTEGER NOT NULL REFERENCES action_audit (id) ON DELETE RESTRICT,
	at          INTEGER NOT NULL,
	effect      TEXT    NOT NULL CHECK (length(effect) BETWEEN 1 AND 40),
	resource    TEXT    NOT NULL CHECK (length(resource) > 0),
	resource_id INTEGER NOT NULL
) STRICT;

CREATE INDEX system_audit_action_id ON system_audit (action_id);

-- The other users an action was about, each with a short note.
CREATE TABLE action_audit_subjects (
	action_id INTEGER NOT NULL REFERENCES action_audit (id) ON DELETE RESTRICT,
	user_id   INTEGER NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
	note      TEXT    NOT NULL CHECK (length(note) BETWEEN 1 AND 80),
	PRIMARY KEY (action_id, user_id)
) STRICT;

CREATE INDEX action_audit_subjects_user_id ON action_audit_subjects (user_id);

CREATE TRIGGER action_audit_never_updated
BEFORE UPDATE ON action_audit
BEGIN
	SELECT RAISE(ABORT, 'the action audit is never changed');
END;

CREATE TRIGGER action_audit_never_deleted
BEFORE DELETE ON action_audit
BEGIN
	SELECT RAISE(ABORT, 'the action audit is never deleted');
END;

CREATE TRIGGER system_audit_never_updated
BEFORE UPDATE ON system_audit
BEGIN
	SELECT RAISE(ABORT, 'the system audit is never changed');
END;

CREATE TRIGGER system_audit_never_deleted
BEFORE DELETE ON system_audit
BEGIN
	SELECT RAISE(ABORT, 'the system audit is never deleted');
END;

CREATE TRIGGER action_audit_subjects_never_updated
BEFORE UPDATE ON action_audit_subjects
BEGIN
	SELECT RAISE(ABORT, 'audit subjects are never changed');
END;

CREATE TRIGGER action_audit_subjects_never_deleted
BEFORE DELETE ON action_audit_subjects
BEGIN
	SELECT RAISE(ABORT, 'audit subjects are never deleted');
END;

-- History and audit rows name users, so a user row is never removed. This
-- also stops INSERT OR REPLACE from deleting an existing user, as recursive
-- triggers are on.
CREATE TRIGGER users_never_deleted
BEFORE DELETE ON users
BEGIN
	SELECT RAISE(ABORT, 'users_never_deleted');
END;
