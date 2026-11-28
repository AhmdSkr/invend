-- Purchases, the stock they bring in, the keys that make a create safe to
-- repeat, and the two views that read stock movements. Moves no data.
--
-- Unlike items, a purchase's rows get their version from the code: one action
-- gives every row it touches the same new version, so a trigger cannot know
-- what it should be. The database only refuses a version that does not rise,
-- and keeps the row each update replaces. None of these rows is ever deleted,
-- so their IDs are never reused without needing AUTOINCREMENT.

CREATE TABLE purchases (
	id         INTEGER PRIMARY KEY,
	supplier   TEXT    CHECK (supplier IS NULL OR supplier <> ''),
	reference  TEXT    CHECK (reference IS NULL OR reference <> ''),
	note       TEXT    CHECK (note IS NULL OR note <> ''),
	-- NULL while the purchase is live.
	voided_at  INTEGER,
	version    INTEGER NOT NULL CHECK (version >= 1),
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
) STRICT;

-- The newest-first list.
CREATE INDEX purchases_created_at ON purchases (created_at, id);

CREATE TABLE purchases_history (
	history_id INTEGER PRIMARY KEY AUTOINCREMENT,
	id         INTEGER NOT NULL,
	supplier   TEXT,
	reference  TEXT,
	note       TEXT,
	voided_at  INTEGER,
	version    INTEGER NOT NULL,
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL,
	UNIQUE (id, version)
) STRICT;

CREATE TRIGGER purchases_history_never_updated
BEFORE UPDATE ON purchases_history
BEGIN
	SELECT RAISE(ABORT, 'purchase history is never changed');
END;

CREATE TRIGGER purchases_history_never_deleted
BEFORE DELETE ON purchases_history
BEGIN
	SELECT RAISE(ABORT, 'purchase history is never deleted');
END;

CREATE TRIGGER purchases_never_deleted
BEFORE DELETE ON purchases
BEGIN
	SELECT RAISE(ABORT, 'purchases are never deleted; void them instead');
END;

-- The code sets the new version; a write that leaves it alone is a mistake.
CREATE TRIGGER purchases_version_must_rise
BEFORE UPDATE ON purchases
WHEN NEW.version <= OLD.version
BEGIN
	SELECT RAISE(ABORT, 'a purchase update must raise the version');
END;

CREATE TRIGGER purchases_keep_version
AFTER UPDATE ON purchases
BEGIN
	INSERT INTO purchases_history (id, supplier, reference, note, voided_at, version, created_at, updated_at)
	VALUES (OLD.id, OLD.supplier, OLD.reference, OLD.note, OLD.voided_at, OLD.version, OLD.created_at, OLD.updated_at);
END;

-- A removed line stays as a row, with its line number; removed_at is NULL
-- while the line is live. unit_cost is in minor units of the currency.
CREATE TABLE purchase_lines (
	id          INTEGER PRIMARY KEY,
	purchase_id INTEGER NOT NULL REFERENCES purchases (id) ON DELETE RESTRICT,
	line_no     INTEGER NOT NULL CHECK (line_no BETWEEN 1 AND 200),
	item_id     INTEGER NOT NULL REFERENCES items (id) ON DELETE RESTRICT,
	quantity    INTEGER NOT NULL CHECK (quantity BETWEEN 1 AND 1000000000),
	returned    INTEGER NOT NULL DEFAULT 0 CHECK (returned BETWEEN 0 AND quantity),
	unit_cost   INTEGER NOT NULL CHECK (unit_cost BETWEEN 0 AND 1000000000000),
	cause       TEXT    CHECK (cause IS NULL OR cause IN ('edit', 'return', 'void')),
	version     INTEGER NOT NULL CHECK (version >= 1),
	removed_at  INTEGER,
	created_at  INTEGER NOT NULL,
	updated_at  INTEGER NOT NULL,
	-- The product can pass what an integer holds, and SQLite then compares it
	-- as a real, which is still far above the limit.
	CHECK (quantity * unit_cost <= 1000000000000),
	UNIQUE (purchase_id, line_no)
) STRICT;

-- An item appears once among a purchase's live lines.
CREATE UNIQUE INDEX purchase_lines_live_item ON purchase_lines (purchase_id, item_id)
WHERE removed_at IS NULL;

-- A line's rows are read by item, for the ledger and for the references.
CREATE INDEX purchase_lines_item_id ON purchase_lines (item_id);

CREATE TABLE purchase_lines_history (
	history_id  INTEGER PRIMARY KEY AUTOINCREMENT,
	id          INTEGER NOT NULL,
	purchase_id INTEGER NOT NULL,
	line_no     INTEGER NOT NULL,
	item_id     INTEGER NOT NULL,
	quantity    INTEGER NOT NULL,
	returned    INTEGER NOT NULL,
	unit_cost   INTEGER NOT NULL,
	cause       TEXT,
	version     INTEGER NOT NULL,
	removed_at  INTEGER,
	created_at  INTEGER NOT NULL,
	updated_at  INTEGER NOT NULL,
	UNIQUE (id, version)
) STRICT;

-- The recorded ledger reads every version of an item's lines.
CREATE INDEX purchase_lines_history_item_id ON purchase_lines_history (item_id);

CREATE TRIGGER purchase_lines_history_never_updated
BEFORE UPDATE ON purchase_lines_history
BEGIN
	SELECT RAISE(ABORT, 'purchase line history is never changed');
END;

CREATE TRIGGER purchase_lines_history_never_deleted
BEFORE DELETE ON purchase_lines_history
BEGIN
	SELECT RAISE(ABORT, 'purchase line history is never deleted');
END;

CREATE TRIGGER purchase_lines_never_deleted
BEFORE DELETE ON purchase_lines
BEGIN
	SELECT RAISE(ABORT, 'purchase lines are never deleted; remove them instead');
END;

CREATE TRIGGER purchase_lines_version_must_rise
BEFORE UPDATE ON purchase_lines
WHEN NEW.version <= OLD.version
BEGIN
	SELECT RAISE(ABORT, 'a purchase line update must raise the version');
END;

-- The ledger follows a line's item through every version of it, so a changed
-- item is a removal and a new line.
CREATE TRIGGER purchase_lines_item_fixed
BEFORE UPDATE OF item_id ON purchase_lines
WHEN NEW.item_id IS NOT OLD.item_id
BEGIN
	SELECT RAISE(ABORT, 'a purchase line keeps its item');
END;

CREATE TRIGGER purchase_lines_keep_version
AFTER UPDATE ON purchase_lines
BEGIN
	INSERT INTO purchase_lines_history (
		id, purchase_id, line_no, item_id, quantity, returned, unit_cost, cause,
		version, removed_at, created_at, updated_at
	)
	VALUES (
		OLD.id, OLD.purchase_id, OLD.line_no, OLD.item_id, OLD.quantity, OLD.returned, OLD.unit_cost, OLD.cause,
		OLD.version, OLD.removed_at, OLD.created_at, OLD.updated_at
	);
END;

-- As no price can be stored before the currency is set, no cost can.
CREATE TRIGGER purchase_lines_cost_needs_currency_insert
BEFORE INSERT ON purchase_lines
WHEN NOT EXISTS (SELECT 1 FROM currency)
BEGIN
	SELECT RAISE(ABORT, 'no cost can be stored before the currency is set');
END;

CREATE TRIGGER purchase_lines_cost_needs_currency_update
BEFORE UPDATE OF unit_cost ON purchase_lines
WHEN NOT EXISTS (SELECT 1 FROM currency)
BEGIN
	SELECT RAISE(ABORT, 'no cost can be stored before the currency is set');
END;

-- Units on hand and what they cost, whole numbers, value in the currency's
-- minor unit. An item with no row holds none. Stock is never kept on items.
CREATE TABLE item_stock (
	item_id  INTEGER PRIMARY KEY REFERENCES items (id) ON DELETE RESTRICT,
	quantity INTEGER NOT NULL CHECK (quantity BETWEEN 0 AND 1000000000),
	value    INTEGER NOT NULL CHECK (value BETWEEN 0 AND 9007199254740991),
	-- Nothing on hand is worth nothing.
	CHECK (quantity > 0 OR value = 0)
) STRICT;

-- The currency now also stands behind stored costs, so it is fixed while any
-- stock exists as well as while any price is stored. These replace the
-- triggers of the baseline.
DROP TRIGGER currency_fixed_once_priced;
DROP TRIGGER currency_kept_once_priced;
DROP TRIGGER currency_not_replaced_once_priced;

CREATE TRIGGER currency_fixed_once_priced
BEFORE UPDATE OF code, exponent ON currency
WHEN (NEW.code IS NOT OLD.code OR NEW.exponent IS NOT OLD.exponent)
	AND (EXISTS (SELECT 1 FROM items WHERE selling_price IS NOT NULL)
		OR EXISTS (SELECT 1 FROM item_stock))
BEGIN
	SELECT RAISE(ABORT, 'the currency cannot change once a price or a cost is stored');
END;

CREATE TRIGGER currency_kept_once_priced
BEFORE DELETE ON currency
WHEN EXISTS (SELECT 1 FROM items WHERE selling_price IS NOT NULL)
	OR EXISTS (SELECT 1 FROM item_stock)
BEGIN
	SELECT RAISE(ABORT, 'the currency cannot be removed once a price or a cost is stored');
END;

-- INSERT OR REPLACE swaps the row without firing the triggers above. A price
-- or a cost needs a currency row, so while one is stored any insert would
-- replace it.
CREATE TRIGGER currency_not_replaced_once_priced
BEFORE INSERT ON currency
WHEN EXISTS (SELECT 1 FROM items WHERE selling_price IS NOT NULL)
	OR EXISTS (SELECT 1 FROM item_stock)
BEGIN
	SELECT RAISE(ABORT, 'the currency cannot change once a price or a cost is stored');
END;

-- Keys that make a create safe to send twice. The request hash is the
-- SHA-256 of the request, and resource names what the key made. Keys are kept
-- forever and are per user.
CREATE TABLE idempotency (
	user_id      INTEGER NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
	key          TEXT    NOT NULL CHECK (length(key) BETWEEN 1 AND 64 AND key NOT GLOB '*[^!-~]*'),
	request_hash BLOB    NOT NULL CHECK (length(request_hash) = 32),
	resource     TEXT    NOT NULL CHECK (resource <> ''),
	resource_id  INTEGER NOT NULL,
	PRIMARY KEY (user_id, key)
) STRICT;

-- Stock as it stands now: each live line's quantity, dated when its document
-- was made. Costs are read from the lines. Neither view promises an order;
-- readers order by at, kind, document and line.
CREATE VIEW ledger_corrected AS
SELECT l.item_id, 'purchase' AS kind, l.purchase_id AS document_id, l.line_no, l.version,
	p.created_at AS at, l.quantity
FROM purchase_lines AS l
JOIN purchases AS p ON p.id = l.purchase_id
WHERE l.removed_at IS NULL;

-- Stock as it was recorded: one row for each version of a line, current or
-- kept, whose quantity differs from the version before it. A removed version
-- counts as none on hand, so its row takes back what the line had. A version
-- that changes only a cost has no row. Each line is followed within its item
-- so a filter on the item reaches the scan of the lines.
CREATE VIEW ledger_recorded AS
WITH versions AS (
	SELECT id, purchase_id, line_no, item_id, version, updated_at, removed_at, quantity
	FROM purchase_lines_history
	UNION ALL
	SELECT id, purchase_id, line_no, item_id, version, updated_at, removed_at, quantity
	FROM purchase_lines
),
effective AS (
	SELECT *, CASE WHEN removed_at IS NULL THEN quantity ELSE 0 END AS held
	FROM versions
),
changes AS (
	SELECT *, held - coalesce(lag(held) OVER (PARTITION BY item_id, id ORDER BY version), 0) AS change
	FROM effective
)
SELECT item_id, 'purchase' AS kind, purchase_id AS document_id, line_no, version, updated_at AS at,
	change AS quantity
FROM changes
WHERE change <> 0;
