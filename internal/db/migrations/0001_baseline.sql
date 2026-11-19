-- The whole schema. Times are Unix milliseconds. Keys, session tokens and API
-- tokens are stored only as their SHA-256. Text rules (lengths, control
-- characters) are checked in Go; the checks here only keep out what no code
-- path should ever write.
--
-- AUTOINCREMENT IDs are never handed out again after a delete: an old link or
-- log line naming one must not come to mean something else.

-- deactivated_at is NULL while the user is active; root is never deactivated.
-- key_version counts the user's keys: every key change adds one, and a
-- session works only while it carries its user's current version.
CREATE TABLE users (
	id             INTEGER PRIMARY KEY AUTOINCREMENT,
	-- The full rule (letters, digits, . _ -) is checked in Go; NOCASE makes
	-- names unique ignoring case while keeping them as typed.
	name           TEXT    NOT NULL UNIQUE COLLATE NOCASE CHECK (length(name) BETWEEN 1 AND 32),
	key_hash       BLOB    NOT NULL UNIQUE CHECK (length(key_hash) = 32),
	is_root        INTEGER NOT NULL CHECK (is_root IN (0, 1)),
	created_at     INTEGER NOT NULL,
	key_issued_at  INTEGER NOT NULL,
	deactivated_at INTEGER CHECK (deactivated_at IS NULL OR is_root = 0),
	key_version    INTEGER NOT NULL DEFAULT 1 CHECK (key_version >= 1),
	version        INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
	updated_at     INTEGER NOT NULL DEFAULT 0
) STRICT;

-- At most one root account.
CREATE UNIQUE INDEX users_one_root ON users (is_root) WHERE is_root = 1;

-- Who is root is fixed when the account is made.
CREATE TRIGGER users_is_root_fixed
BEFORE UPDATE OF is_root ON users
WHEN NEW.is_root IS NOT OLD.is_root
BEGIN
	SELECT RAISE(ABORT, 'no user can become root or stop being root');
END;

-- History and audit rows name users, so a user row is never removed. This
-- also stops INSERT OR REPLACE from deleting an existing user, as recursive
-- triggers are on.
CREATE TRIGGER users_never_deleted
BEFORE DELETE ON users
BEGIN
	SELECT RAISE(ABORT, 'users_never_deleted');
END;

CREATE TABLE sessions (
	id           INTEGER PRIMARY KEY AUTOINCREMENT,
	token_hash   BLOB    NOT NULL UNIQUE CHECK (length(token_hash) = 32),
	user_id      INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
	device       TEXT    NOT NULL,
	created_at   INTEGER NOT NULL,
	last_used_at INTEGER NOT NULL,
	expires_at   INTEGER NOT NULL,
	key_version  INTEGER NOT NULL DEFAULT 1
) STRICT;

CREATE INDEX sessions_user_id ON sessions (user_id);
CREATE INDEX sessions_expires_at ON sessions (expires_at);

-- API tokens: secrets a user makes for programs, each acting as that user.
-- expires_at, last_used_at and revoked_at are NULL for never. Revoked and
-- expired rows are kept for 30 days so their owner can see them, then
-- deleted. A user who has tokens cannot be deleted.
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

-- Let the 30-day prune find revoked and expired tokens by index. Each holds
-- only the rows that have the time it covers.
CREATE INDEX tokens_revoked_at ON tokens (revoked_at) WHERE revoked_at IS NOT NULL;
CREATE INDEX tokens_expires_at ON tokens (expires_at) WHERE expires_at IS NOT NULL;

-- Each image is a row of its own that is never changed; an item points at its
-- current one. sha256 is the digest of bytes, or empty when it is unknown.
CREATE TABLE images (
	id         INTEGER PRIMARY KEY,
	sha256     BLOB    NOT NULL CHECK (length(sha256) IN (0, 32)),
	type       TEXT    NOT NULL CHECK (type IN ('image/png', 'image/jpeg', 'image/webp')),
	bytes      BLOB    NOT NULL CHECK (length(bytes) BETWEEN 1 AND 512000),
	created_at INTEGER NOT NULL
) STRICT;

-- Only real digests are unique.
CREATE UNIQUE INDEX images_sha256 ON images (sha256) WHERE length(sha256) > 0;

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

-- Items are never deleted, so their IDs are never reused without needing
-- AUTOINCREMENT.
CREATE TABLE items (
	id            INTEGER PRIMARY KEY,
	-- NOCASE makes SKUs unique ignoring ASCII case while keeping them as typed.
	sku           TEXT    NOT NULL UNIQUE COLLATE NOCASE CHECK (sku <> ''),
	name          TEXT    NOT NULL CHECK (name <> ''),
	description   TEXT,
	unit          TEXT,
	category      TEXT,
	-- Minor units of the currency; NULL is no price, 0 is a price.
	selling_price INTEGER CHECK (selling_price BETWEEN 0 AND 1000000000000000),
	version       INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
	-- NULL while the item is active.
	archived_at   INTEGER,
	created_at    INTEGER NOT NULL,
	updated_at    INTEGER NOT NULL,
	image_id      INTEGER REFERENCES images (id) ON DELETE RESTRICT
) STRICT;

-- The list is ordered by name ignoring case, then ID.
CREATE INDEX items_name ON items (name COLLATE NOCASE, id);
CREATE INDEX items_category ON items (category);
-- Answers "is any price stored?" without scanning every item.
CREATE INDEX items_priced ON items (id) WHERE selling_price IS NOT NULL;

CREATE TRIGGER items_never_deleted
BEFORE DELETE ON items
BEGIN
	SELECT RAISE(ABORT, 'items are never deleted; archive them instead');
END;

CREATE TABLE item_tags (
	item_id INTEGER NOT NULL REFERENCES items (id) ON DELETE RESTRICT,
	tag     TEXT    NOT NULL COLLATE NOCASE CHECK (tag <> ''),
	UNIQUE (item_id, tag)
) STRICT;

-- The deployment's one currency, at most one row. The exponent is stored
-- rather than looked up, so a later change to the code table cannot move the
-- decimal point of stored prices.
CREATE TABLE currency (
	id         INTEGER PRIMARY KEY CHECK (id = 1),
	code       TEXT    NOT NULL CHECK (length(code) = 3 AND code GLOB '[A-Z][A-Z][A-Z]'),
	exponent   INTEGER NOT NULL CHECK (exponent BETWEEN 0 AND 3),
	symbol     TEXT    NOT NULL CHECK (symbol <> ''),
	version    INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
	updated_at INTEGER NOT NULL DEFAULT 0
) STRICT;

-- Stored prices are minor units of the stored currency: changing it would
-- silently reprice them.
CREATE TRIGGER currency_fixed_once_priced
BEFORE UPDATE OF code, exponent ON currency
WHEN (NEW.code IS NOT OLD.code OR NEW.exponent IS NOT OLD.exponent)
	AND EXISTS (SELECT 1 FROM items WHERE selling_price IS NOT NULL)
BEGIN
	SELECT RAISE(ABORT, 'the currency cannot change once a price is stored');
END;

CREATE TRIGGER currency_kept_once_priced
BEFORE DELETE ON currency
WHEN EXISTS (SELECT 1 FROM items WHERE selling_price IS NOT NULL)
BEGIN
	SELECT RAISE(ABORT, 'the currency cannot be removed once a price is stored');
END;

-- INSERT OR REPLACE swaps the row without firing the triggers above. A price
-- needs a currency row, so while one is stored any insert would replace it.
CREATE TRIGGER currency_not_replaced_once_priced
BEFORE INSERT ON currency
WHEN EXISTS (SELECT 1 FROM items WHERE selling_price IS NOT NULL)
BEGIN
	SELECT RAISE(ABORT, 'the currency cannot change once a price is stored');
END;

CREATE TRIGGER items_price_needs_currency_insert
BEFORE INSERT ON items
WHEN NEW.selling_price IS NOT NULL AND NOT EXISTS (SELECT 1 FROM currency)
BEGIN
	SELECT RAISE(ABORT, 'no price can be stored before the currency is set');
END;

CREATE TRIGGER items_price_needs_currency_update
BEFORE UPDATE OF selling_price ON items
WHEN NEW.selling_price IS NOT NULL AND NOT EXISTS (SELECT 1 FROM currency)
BEGIN
	SELECT RAISE(ABORT, 'no price can be stored before the currency is set');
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
-- and how they were signed in. Session, token and resource IDs have no
-- foreign keys: pruning sessions and tokens must not be blocked by, or erase,
-- the record of what they did. token_label is the label the token had then.
-- address is NULL when unknown, and is never kept for the command line.
-- version is the version the action raised, or NULL when it raised none.
-- Nothing here holds a key, token, hash, setup code or cookie.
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

-- The other users an action was about, each with a short note.
CREATE TABLE action_audit_subjects (
	action_id INTEGER NOT NULL REFERENCES action_audit (id) ON DELETE RESTRICT,
	user_id   INTEGER NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
	note      TEXT    NOT NULL CHECK (length(note) BETWEEN 1 AND 80),
	PRIMARY KEY (action_id, user_id)
) STRICT;

CREATE INDEX action_audit_subjects_user_id ON action_audit_subjects (user_id);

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
