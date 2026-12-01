-- Sales and the stock they take out, the two views that read stock movements
-- now with sales, and an item's unit made required.
--
-- SQLite cannot change a column, so items and items_history are rebuilt: a new
-- table, the rows copied, the old one dropped, the new one renamed. The copy
-- writes no version and no history row, as the triggers on the new tables are
-- made after it. The runner turns foreign keys off around a migration, so the
-- tables that refer to items keep their rows, and checks them before it
-- commits.

-- The views are made again below with sales.
DROP VIEW ledger_corrected;
DROP VIEW ledger_recorded;

-- These read items, and a rename refuses while anything names a table that is
-- missing. They are made again below as they were.
DROP TRIGGER currency_fixed_once_priced;
DROP TRIGGER currency_kept_once_priced;
DROP TRIGGER currency_not_replaced_once_priced;

CREATE TABLE items_new (
	id            INTEGER PRIMARY KEY,
	-- NOCASE makes SKUs unique ignoring ASCII case while keeping them as typed.
	sku           TEXT    NOT NULL UNIQUE COLLATE NOCASE CHECK (sku <> ''),
	name          TEXT    NOT NULL CHECK (name <> ''),
	description   TEXT,
	unit          TEXT    NOT NULL DEFAULT 'pcs' CHECK (length(trim(unit)) > 0),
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

-- An item with no unit, or a blank one, counts in pieces.
INSERT INTO items_new (
	id, sku, name, description, unit, category, selling_price,
	version, archived_at, created_at, updated_at, image_id
)
SELECT
	id, sku, name, description, CASE WHEN length(trim(unit)) > 0 THEN unit ELSE 'pcs' END, category, selling_price,
	version, archived_at, created_at, updated_at, image_id
FROM items;

CREATE TABLE items_history_new (
	history_id    INTEGER PRIMARY KEY AUTOINCREMENT,
	id            INTEGER NOT NULL,
	sku           TEXT    NOT NULL,
	name          TEXT    NOT NULL,
	description   TEXT,
	unit          TEXT    NOT NULL DEFAULT 'pcs',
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

INSERT INTO items_history_new (
	history_id, id, sku, name, description, unit, category, selling_price, image_id,
	version, archived_at, created_at, updated_at, tags
)
SELECT
	history_id, id, sku, name, description, CASE WHEN length(trim(unit)) > 0 THEN unit ELSE 'pcs' END, category, selling_price, image_id,
	version, archived_at, created_at, updated_at, tags
FROM items_history;

DROP TABLE items;
DROP TABLE items_history;
ALTER TABLE items_new RENAME TO items;
ALTER TABLE items_history_new RENAME TO items_history;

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

CREATE TRIGGER currency_not_replaced_once_priced
BEFORE INSERT ON currency
WHEN EXISTS (SELECT 1 FROM items WHERE selling_price IS NOT NULL)
	OR EXISTS (SELECT 1 FROM item_stock)
BEGIN
	SELECT RAISE(ABORT, 'the currency cannot change once a price or a cost is stored');
END;

-- As for purchases, a sale's rows get their version from the code. The
-- database only refuses a version that does not rise, and keeps the row each
-- update replaces. None of these rows is ever deleted.
CREATE TABLE sales (
	id         INTEGER PRIMARY KEY,
	client     TEXT    CHECK (client IS NULL OR client <> ''),
	reference  TEXT    CHECK (reference IS NULL OR reference <> ''),
	note       TEXT    CHECK (note IS NULL OR note <> ''),
	-- NULL while the sale is live.
	voided_at  INTEGER,
	version    INTEGER NOT NULL CHECK (version >= 1),
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
) STRICT;

-- The newest-first list.
CREATE INDEX sales_created_at ON sales (created_at, id);

CREATE TABLE sales_history (
	history_id INTEGER PRIMARY KEY AUTOINCREMENT,
	id         INTEGER NOT NULL,
	client     TEXT,
	reference  TEXT,
	note       TEXT,
	voided_at  INTEGER,
	version    INTEGER NOT NULL,
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL,
	UNIQUE (id, version)
) STRICT;

CREATE TRIGGER sales_history_never_updated
BEFORE UPDATE ON sales_history
BEGIN
	SELECT RAISE(ABORT, 'sale history is never changed');
END;

CREATE TRIGGER sales_history_never_deleted
BEFORE DELETE ON sales_history
BEGIN
	SELECT RAISE(ABORT, 'sale history is never deleted');
END;

CREATE TRIGGER sales_never_deleted
BEFORE DELETE ON sales
BEGIN
	SELECT RAISE(ABORT, 'sales are never deleted; void them instead');
END;

-- The code sets the new version; a write that leaves it alone is a mistake.
CREATE TRIGGER sales_version_must_rise
BEFORE UPDATE ON sales
WHEN NEW.version <= OLD.version
BEGIN
	SELECT RAISE(ABORT, 'a sale update must raise the version');
END;

CREATE TRIGGER sales_keep_version
AFTER UPDATE ON sales
BEGIN
	INSERT INTO sales_history (id, client, reference, note, voided_at, version, created_at, updated_at)
	VALUES (OLD.id, OLD.client, OLD.reference, OLD.note, OLD.voided_at, OLD.version, OLD.created_at, OLD.updated_at);
END;

-- A removed line stays as a row, with its line number; removed_at is NULL
-- while the line is live. unit_price is in minor units of the currency, and
-- line_cost is what the units sold cost, in the same.
CREATE TABLE sale_lines (
	id          INTEGER PRIMARY KEY,
	sale_id     INTEGER NOT NULL REFERENCES sales (id) ON DELETE RESTRICT,
	line_no     INTEGER NOT NULL CHECK (line_no BETWEEN 1 AND 200),
	item_id     INTEGER NOT NULL REFERENCES items (id) ON DELETE RESTRICT,
	quantity    INTEGER NOT NULL CHECK (quantity BETWEEN 1 AND 1000000000),
	refunded    INTEGER NOT NULL DEFAULT 0 CHECK (refunded BETWEEN 0 AND quantity),
	unit_price  INTEGER NOT NULL CHECK (unit_price BETWEEN 1 AND 1000000000000),
	line_cost   INTEGER NOT NULL CHECK (line_cost BETWEEN 0 AND 9007199254740991),
	cause       TEXT    CHECK (cause IS NULL OR cause IN ('edit', 'refund', 'recost', 'void')),
	version     INTEGER NOT NULL CHECK (version >= 1),
	removed_at  INTEGER,
	created_at  INTEGER NOT NULL,
	updated_at  INTEGER NOT NULL,
	-- The product can pass what an integer holds, and SQLite then compares it
	-- as a real, which is still far above the limit.
	CHECK (quantity * unit_price <= 1000000000000),
	UNIQUE (sale_id, line_no)
) STRICT;

-- An item appears once among a sale's live lines.
CREATE UNIQUE INDEX sale_lines_live_item ON sale_lines (sale_id, item_id)
WHERE removed_at IS NULL;

-- A line's rows are read by item, for the ledger and for the references.
CREATE INDEX sale_lines_item_id ON sale_lines (item_id);

CREATE TABLE sale_lines_history (
	history_id  INTEGER PRIMARY KEY AUTOINCREMENT,
	id          INTEGER NOT NULL,
	sale_id     INTEGER NOT NULL,
	line_no     INTEGER NOT NULL,
	item_id     INTEGER NOT NULL,
	quantity    INTEGER NOT NULL,
	refunded    INTEGER NOT NULL,
	unit_price  INTEGER NOT NULL,
	line_cost   INTEGER NOT NULL,
	cause       TEXT,
	version     INTEGER NOT NULL,
	removed_at  INTEGER,
	created_at  INTEGER NOT NULL,
	updated_at  INTEGER NOT NULL,
	UNIQUE (id, version)
) STRICT;

-- The recorded ledger reads every version of an item's lines.
CREATE INDEX sale_lines_history_item_id ON sale_lines_history (item_id);

CREATE TRIGGER sale_lines_history_never_updated
BEFORE UPDATE ON sale_lines_history
BEGIN
	SELECT RAISE(ABORT, 'sale line history is never changed');
END;

CREATE TRIGGER sale_lines_history_never_deleted
BEFORE DELETE ON sale_lines_history
BEGIN
	SELECT RAISE(ABORT, 'sale line history is never deleted');
END;

CREATE TRIGGER sale_lines_never_deleted
BEFORE DELETE ON sale_lines
BEGIN
	SELECT RAISE(ABORT, 'sale lines are never deleted; remove them instead');
END;

CREATE TRIGGER sale_lines_version_must_rise
BEFORE UPDATE ON sale_lines
WHEN NEW.version <= OLD.version
BEGIN
	SELECT RAISE(ABORT, 'a sale line update must raise the version');
END;

-- The ledger follows a line's item through every version of it, so a changed
-- item is a removal and a new line.
CREATE TRIGGER sale_lines_item_fixed
BEFORE UPDATE OF item_id ON sale_lines
WHEN NEW.item_id IS NOT OLD.item_id
BEGIN
	SELECT RAISE(ABORT, 'a sale line keeps its item');
END;

CREATE TRIGGER sale_lines_keep_version
AFTER UPDATE ON sale_lines
BEGIN
	INSERT INTO sale_lines_history (
		id, sale_id, line_no, item_id, quantity, refunded, unit_price, line_cost, cause,
		version, removed_at, created_at, updated_at
	)
	VALUES (
		OLD.id, OLD.sale_id, OLD.line_no, OLD.item_id, OLD.quantity, OLD.refunded, OLD.unit_price, OLD.line_cost, OLD.cause,
		OLD.version, OLD.removed_at, OLD.created_at, OLD.updated_at
	);
END;

-- No price can be stored before the currency is set.
CREATE TRIGGER sale_lines_price_needs_currency_insert
BEFORE INSERT ON sale_lines
WHEN NOT EXISTS (SELECT 1 FROM currency)
BEGIN
	SELECT RAISE(ABORT, 'no price can be stored before the currency is set');
END;

CREATE TRIGGER sale_lines_price_needs_currency_update
BEFORE UPDATE OF unit_price ON sale_lines
WHEN NOT EXISTS (SELECT 1 FROM currency)
BEGIN
	SELECT RAISE(ABORT, 'no price can be stored before the currency is set');
END;

-- Stock as it stands now: each live line's quantity, dated when its document
-- was made, taken out for a sale. Costs are read from the lines. Neither view
-- promises an order; readers order by at, kind, document and line.
CREATE VIEW ledger_corrected AS
SELECT l.item_id, 'purchase' AS kind, l.purchase_id AS document_id, l.line_no, l.version,
	p.created_at AS at, l.quantity
FROM purchase_lines AS l
JOIN purchases AS p ON p.id = l.purchase_id
WHERE l.removed_at IS NULL
UNION ALL
SELECT l.item_id, 'sale' AS kind, l.sale_id AS document_id, l.line_no, l.version,
	s.created_at AS at, -l.quantity
FROM sale_lines AS l
JOIN sales AS s ON s.id = l.sale_id
WHERE l.removed_at IS NULL;

-- Stock as it was recorded: one row for each version of a line, current or
-- kept, whose quantity differs from the version before it. A removed version
-- counts as none on hand, so its row takes back what the line had. A version
-- that changes only a cost or a price has no row. A sale line counts what it
-- took out as negative. Purchase and sale lines number their IDs apart, so
-- each line is followed within its item and kind, the item first so a filter
-- on the item reaches the scan of the lines.
CREATE VIEW ledger_recorded AS
WITH versions AS (
	SELECT 'purchase' AS kind, id, purchase_id AS document_id, line_no, item_id, version, updated_at, removed_at, quantity
	FROM purchase_lines_history
	UNION ALL
	SELECT 'purchase', id, purchase_id, line_no, item_id, version, updated_at, removed_at, quantity
	FROM purchase_lines
	UNION ALL
	SELECT 'sale', id, sale_id, line_no, item_id, version, updated_at, removed_at, -quantity
	FROM sale_lines_history
	UNION ALL
	SELECT 'sale', id, sale_id, line_no, item_id, version, updated_at, removed_at, -quantity
	FROM sale_lines
),
effective AS (
	SELECT *, CASE WHEN removed_at IS NULL THEN quantity ELSE 0 END AS held
	FROM versions
),
changes AS (
	SELECT *, held - coalesce(lag(held) OVER (PARTITION BY item_id, kind, id ORDER BY version), 0) AS change
	FROM effective
)
SELECT item_id, kind, document_id, line_no, version, updated_at AS at,
	change AS quantity
FROM changes
WHERE change <> 0;
