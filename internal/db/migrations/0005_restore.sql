-- The restore cause on purchase and sale lines: a line's version can now come
-- from a restore of an older one. Moves no data and changes no other column.
--
-- SQLite cannot change a CHECK, so the four line tables are rebuilt as in the
-- sales migration: a new table, the rows copied, the old one dropped, the new
-- one renamed. The copy writes no version and no history row, as the
-- triggers on the new tables are made after it. History rows keep their
-- history_id, and each history table's counter in sqlite_sequence stays where
-- it was. No other table refers to these, so foreign keys have nothing to
-- check.

-- The views read the lines, and a rename refuses while anything names a table
-- that is missing. They are made again below as they were.
DROP VIEW ledger_corrected;
DROP VIEW ledger_recorded;

CREATE TABLE purchase_lines_new (
	id          INTEGER PRIMARY KEY,
	purchase_id INTEGER NOT NULL REFERENCES purchases (id) ON DELETE RESTRICT,
	line_no     INTEGER NOT NULL CHECK (line_no BETWEEN 1 AND 200),
	item_id     INTEGER NOT NULL REFERENCES items (id) ON DELETE RESTRICT,
	quantity    INTEGER NOT NULL CHECK (quantity BETWEEN 1 AND 1000000000),
	returned    INTEGER NOT NULL DEFAULT 0 CHECK (returned BETWEEN 0 AND quantity),
	unit_cost   INTEGER NOT NULL CHECK (unit_cost BETWEEN 0 AND 1000000000000),
	cause       TEXT    CHECK (cause IS NULL OR cause IN ('edit', 'return', 'void', 'restore')),
	version     INTEGER NOT NULL CHECK (version >= 1),
	removed_at  INTEGER,
	created_at  INTEGER NOT NULL,
	updated_at  INTEGER NOT NULL,
	-- The product can pass what an integer holds, and SQLite then compares it
	-- as a real, which is still far above the limit.
	CHECK (quantity * unit_cost <= 1000000000000),
	UNIQUE (purchase_id, line_no)
) STRICT;

INSERT INTO purchase_lines_new (
	id, purchase_id, line_no, item_id, quantity, returned, unit_cost, cause,
	version, removed_at, created_at, updated_at
)
SELECT
	id, purchase_id, line_no, item_id, quantity, returned, unit_cost, cause,
	version, removed_at, created_at, updated_at
FROM purchase_lines;

CREATE TABLE purchase_lines_history_new (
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

INSERT INTO purchase_lines_history_new (
	history_id, id, purchase_id, line_no, item_id, quantity, returned, unit_cost, cause,
	version, removed_at, created_at, updated_at
)
SELECT
	history_id, id, purchase_id, line_no, item_id, quantity, returned, unit_cost, cause,
	version, removed_at, created_at, updated_at
FROM purchase_lines_history;

-- A copy of the rows leaves the counter at the highest history_id copied;
-- this puts it back to the old table's.
UPDATE sqlite_sequence SET seq = (SELECT seq FROM sqlite_sequence WHERE name = 'purchase_lines_history')
WHERE name = 'purchase_lines_history_new'
	AND EXISTS (SELECT 1 FROM sqlite_sequence WHERE name = 'purchase_lines_history');

CREATE TABLE sale_lines_new (
	id          INTEGER PRIMARY KEY,
	sale_id     INTEGER NOT NULL REFERENCES sales (id) ON DELETE RESTRICT,
	line_no     INTEGER NOT NULL CHECK (line_no BETWEEN 1 AND 200),
	item_id     INTEGER NOT NULL REFERENCES items (id) ON DELETE RESTRICT,
	quantity    INTEGER NOT NULL CHECK (quantity BETWEEN 1 AND 1000000000),
	refunded    INTEGER NOT NULL DEFAULT 0 CHECK (refunded BETWEEN 0 AND quantity),
	unit_price  INTEGER NOT NULL CHECK (unit_price BETWEEN 1 AND 1000000000000),
	line_cost   INTEGER NOT NULL CHECK (line_cost BETWEEN 0 AND 9007199254740991),
	cause       TEXT    CHECK (cause IS NULL OR cause IN ('edit', 'refund', 'recost', 'void', 'restore')),
	version     INTEGER NOT NULL CHECK (version >= 1),
	removed_at  INTEGER,
	created_at  INTEGER NOT NULL,
	updated_at  INTEGER NOT NULL,
	-- The product can pass what an integer holds, and SQLite then compares it
	-- as a real, which is still far above the limit.
	CHECK (quantity * unit_price <= 1000000000000),
	UNIQUE (sale_id, line_no)
) STRICT;

INSERT INTO sale_lines_new (
	id, sale_id, line_no, item_id, quantity, refunded, unit_price, line_cost, cause,
	version, removed_at, created_at, updated_at
)
SELECT
	id, sale_id, line_no, item_id, quantity, refunded, unit_price, line_cost, cause,
	version, removed_at, created_at, updated_at
FROM sale_lines;

CREATE TABLE sale_lines_history_new (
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

INSERT INTO sale_lines_history_new (
	history_id, id, sale_id, line_no, item_id, quantity, refunded, unit_price, line_cost, cause,
	version, removed_at, created_at, updated_at
)
SELECT
	history_id, id, sale_id, line_no, item_id, quantity, refunded, unit_price, line_cost, cause,
	version, removed_at, created_at, updated_at
FROM sale_lines_history;

UPDATE sqlite_sequence SET seq = (SELECT seq FROM sqlite_sequence WHERE name = 'sale_lines_history')
WHERE name = 'sale_lines_history_new'
	AND EXISTS (SELECT 1 FROM sqlite_sequence WHERE name = 'sale_lines_history');

DROP TABLE purchase_lines;
DROP TABLE purchase_lines_history;
DROP TABLE sale_lines;
DROP TABLE sale_lines_history;
ALTER TABLE purchase_lines_new RENAME TO purchase_lines;
ALTER TABLE purchase_lines_history_new RENAME TO purchase_lines_history;
ALTER TABLE sale_lines_new RENAME TO sale_lines;
ALTER TABLE sale_lines_history_new RENAME TO sale_lines_history;

-- An item appears once among a purchase's live lines.
CREATE UNIQUE INDEX purchase_lines_live_item ON purchase_lines (purchase_id, item_id)
WHERE removed_at IS NULL;

-- A line's rows are read by item, for the ledger and for the references.
CREATE INDEX purchase_lines_item_id ON purchase_lines (item_id);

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

-- An item appears once among a sale's live lines.
CREATE UNIQUE INDEX sale_lines_live_item ON sale_lines (sale_id, item_id)
WHERE removed_at IS NULL;

-- A line's rows are read by item, for the ledger and for the references.
CREATE INDEX sale_lines_item_id ON sale_lines (item_id);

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
