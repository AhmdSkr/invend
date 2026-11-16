-- Items, their tags and image, and the deployment's one currency. Times are
-- Unix milliseconds. Text rules (lengths, control characters) are checked in
-- Go; the checks here only keep out what no code path should ever write.
--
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
	updated_at    INTEGER NOT NULL
) STRICT;

-- The list is ordered by name ignoring case, then ID.
CREATE INDEX items_name ON items (name COLLATE NOCASE, id);
CREATE INDEX items_category ON items (category);
-- Answers "is any price stored?" without scanning every item.
CREATE INDEX items_priced ON items (id) WHERE selling_price IS NOT NULL;

CREATE TABLE item_tags (
	item_id INTEGER NOT NULL REFERENCES items (id) ON DELETE RESTRICT,
	tag     TEXT    NOT NULL COLLATE NOCASE CHECK (tag <> ''),
	UNIQUE (item_id, tag)
) STRICT;

-- Kept apart so listing items never reads image bytes.
CREATE TABLE item_images (
	item_id INTEGER PRIMARY KEY REFERENCES items (id) ON DELETE RESTRICT,
	type    TEXT    NOT NULL CHECK (type IN ('image/png', 'image/jpeg', 'image/webp')),
	bytes   BLOB    NOT NULL CHECK (length(bytes) BETWEEN 1 AND 512000)
) STRICT;

-- At most one row. The exponent is stored rather than looked up, so a later
-- change to the code table cannot move the decimal point of stored prices.
CREATE TABLE currency (
	id       INTEGER PRIMARY KEY CHECK (id = 1),
	code     TEXT    NOT NULL CHECK (length(code) = 3 AND code GLOB '[A-Z][A-Z][A-Z]'),
	exponent INTEGER NOT NULL CHECK (exponent BETWEEN 0 AND 3),
	symbol   TEXT    NOT NULL CHECK (symbol <> ''),
	version  INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1)
) STRICT;

CREATE TRIGGER items_never_deleted
BEFORE DELETE ON items
BEGIN
	SELECT RAISE(ABORT, 'items are never deleted; archive them instead');
END;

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
