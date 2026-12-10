-- Waste, which takes spoiled or lost stock out, stocktakes, which set what was
-- counted against what the books expected, and the two views that read stock
-- movements now with both. Moves no data.
--
-- As for sales and purchases, these rows get their version from the code. The
-- database only refuses a version that does not rise, and keeps the row each
-- update replaces. None of these rows is ever deleted.

-- The views are made again below with waste and stocktakes.
DROP VIEW ledger_corrected;
DROP VIEW ledger_recorded;

CREATE TABLE wastes (
	id         INTEGER PRIMARY KEY,
	note       TEXT    NOT NULL CHECK (note <> ''),
	-- NULL while the waste is live.
	voided_at  INTEGER,
	version    INTEGER NOT NULL CHECK (version >= 1),
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
) STRICT;

CREATE TABLE wastes_history (
	history_id INTEGER PRIMARY KEY AUTOINCREMENT,
	id         INTEGER NOT NULL,
	note       TEXT    NOT NULL,
	voided_at  INTEGER,
	version    INTEGER NOT NULL,
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL,
	UNIQUE (id, version)
) STRICT;

CREATE TRIGGER wastes_history_never_updated
BEFORE UPDATE ON wastes_history
BEGIN
	SELECT RAISE(ABORT, 'waste history is never changed');
END;

CREATE TRIGGER wastes_history_never_deleted
BEFORE DELETE ON wastes_history
BEGIN
	SELECT RAISE(ABORT, 'waste history is never deleted');
END;

CREATE TRIGGER wastes_never_deleted
BEFORE DELETE ON wastes
BEGIN
	SELECT RAISE(ABORT, 'wastes are never deleted; void them instead');
END;

-- The code sets the new version; a write that leaves it alone is a mistake.
CREATE TRIGGER wastes_version_must_rise
BEFORE UPDATE ON wastes
WHEN NEW.version <= OLD.version
BEGIN
	SELECT RAISE(ABORT, 'a waste update must raise the version');
END;

CREATE TRIGGER wastes_keep_version
AFTER UPDATE ON wastes
BEGIN
	INSERT INTO wastes_history (id, note, voided_at, version, created_at, updated_at)
	VALUES (OLD.id, OLD.note, OLD.voided_at, OLD.version, OLD.created_at, OLD.updated_at);
END;

-- A removed line stays as a row, with its line number; removed_at is NULL
-- while the line is live. line_cost is what the units wasted cost, in minor
-- units of the currency.
CREATE TABLE waste_lines (
	id         INTEGER PRIMARY KEY,
	waste_id   INTEGER NOT NULL REFERENCES wastes (id) ON DELETE RESTRICT,
	line_no    INTEGER NOT NULL CHECK (line_no BETWEEN 1 AND 200),
	item_id    INTEGER NOT NULL REFERENCES items (id) ON DELETE RESTRICT,
	quantity   INTEGER NOT NULL CHECK (quantity >= 1),
	line_cost  INTEGER NOT NULL CHECK (line_cost BETWEEN 0 AND 9007199254740991),
	cause      TEXT    CHECK (cause IS NULL OR cause IN ('edit', 'recost', 'void', 'restore')),
	version    INTEGER NOT NULL CHECK (version >= 1),
	removed_at INTEGER,
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL,
	UNIQUE (waste_id, line_no)
) STRICT;

-- An item appears once among a waste's live lines.
CREATE UNIQUE INDEX waste_lines_live_item ON waste_lines (waste_id, item_id)
WHERE removed_at IS NULL;

-- A line's rows are read by item, for the ledger and for the references.
CREATE INDEX waste_lines_item_id ON waste_lines (item_id);

CREATE TABLE waste_lines_history (
	history_id INTEGER PRIMARY KEY AUTOINCREMENT,
	id         INTEGER NOT NULL,
	waste_id   INTEGER NOT NULL,
	line_no    INTEGER NOT NULL,
	item_id    INTEGER NOT NULL,
	quantity   INTEGER NOT NULL,
	line_cost  INTEGER NOT NULL,
	cause      TEXT,
	version    INTEGER NOT NULL,
	removed_at INTEGER,
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL,
	UNIQUE (id, version)
) STRICT;

-- The recorded ledger reads every version of an item's lines.
CREATE INDEX waste_lines_history_item_id ON waste_lines_history (item_id);

CREATE TRIGGER waste_lines_history_never_updated
BEFORE UPDATE ON waste_lines_history
BEGIN
	SELECT RAISE(ABORT, 'waste line history is never changed');
END;

CREATE TRIGGER waste_lines_history_never_deleted
BEFORE DELETE ON waste_lines_history
BEGIN
	SELECT RAISE(ABORT, 'waste line history is never deleted');
END;

CREATE TRIGGER waste_lines_never_deleted
BEFORE DELETE ON waste_lines
BEGIN
	SELECT RAISE(ABORT, 'waste lines are never deleted; remove them instead');
END;

CREATE TRIGGER waste_lines_version_must_rise
BEFORE UPDATE ON waste_lines
WHEN NEW.version <= OLD.version
BEGIN
	SELECT RAISE(ABORT, 'a waste line update must raise the version');
END;

-- The ledger follows a line's item through every version of it, so a changed
-- item is a removal and a new line.
CREATE TRIGGER waste_lines_item_fixed
BEFORE UPDATE OF item_id ON waste_lines
WHEN NEW.item_id IS NOT OLD.item_id
BEGIN
	SELECT RAISE(ABORT, 'a waste line keeps its item');
END;

CREATE TRIGGER waste_lines_keep_version
AFTER UPDATE ON waste_lines
BEGIN
	INSERT INTO waste_lines_history (
		id, waste_id, line_no, item_id, quantity, line_cost, cause,
		version, removed_at, created_at, updated_at
	)
	VALUES (
		OLD.id, OLD.waste_id, OLD.line_no, OLD.item_id, OLD.quantity, OLD.line_cost, OLD.cause,
		OLD.version, OLD.removed_at, OLD.created_at, OLD.updated_at
	);
END;

-- As no price can be stored before the currency is set, no cost can.
CREATE TRIGGER waste_lines_cost_needs_currency_insert
BEFORE INSERT ON waste_lines
WHEN NOT EXISTS (SELECT 1 FROM currency)
BEGIN
	SELECT RAISE(ABORT, 'no cost can be stored before the currency is set');
END;

CREATE TRIGGER waste_lines_cost_needs_currency_update
BEFORE UPDATE OF line_cost ON waste_lines
WHEN NOT EXISTS (SELECT 1 FROM currency)
BEGIN
	SELECT RAISE(ABORT, 'no cost can be stored before the currency is set');
END;

CREATE TABLE stocktakes (
	id         INTEGER PRIMARY KEY,
	note       TEXT    NOT NULL CHECK (note <> ''),
	-- NULL while the stocktake is live.
	voided_at  INTEGER,
	version    INTEGER NOT NULL CHECK (version >= 1),
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
) STRICT;

CREATE TABLE stocktakes_history (
	history_id INTEGER PRIMARY KEY AUTOINCREMENT,
	id         INTEGER NOT NULL,
	note       TEXT    NOT NULL,
	voided_at  INTEGER,
	version    INTEGER NOT NULL,
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL,
	UNIQUE (id, version)
) STRICT;

CREATE TRIGGER stocktakes_history_never_updated
BEFORE UPDATE ON stocktakes_history
BEGIN
	SELECT RAISE(ABORT, 'stocktake history is never changed');
END;

CREATE TRIGGER stocktakes_history_never_deleted
BEFORE DELETE ON stocktakes_history
BEGIN
	SELECT RAISE(ABORT, 'stocktake history is never deleted');
END;

CREATE TRIGGER stocktakes_never_deleted
BEFORE DELETE ON stocktakes
BEGIN
	SELECT RAISE(ABORT, 'stocktakes are never deleted; void them instead');
END;

CREATE TRIGGER stocktakes_version_must_rise
BEFORE UPDATE ON stocktakes
WHEN NEW.version <= OLD.version
BEGIN
	SELECT RAISE(ABORT, 'a stocktake update must raise the version');
END;

CREATE TRIGGER stocktakes_keep_version
AFTER UPDATE ON stocktakes
BEGIN
	INSERT INTO stocktakes_history (id, note, voided_at, version, created_at, updated_at)
	VALUES (OLD.id, OLD.note, OLD.voided_at, OLD.version, OLD.created_at, OLD.updated_at);
END;

-- As for waste lines. expected is what the books held, counted what was
-- found; the change is their difference, which the views compute, so it is
-- not stored. unit_cost is what each unit found beyond the books cost, so
-- only a line that found more has one.
CREATE TABLE stocktake_lines (
	id           INTEGER PRIMARY KEY,
	stocktake_id INTEGER NOT NULL REFERENCES stocktakes (id) ON DELETE RESTRICT,
	line_no      INTEGER NOT NULL CHECK (line_no BETWEEN 1 AND 200),
	item_id      INTEGER NOT NULL REFERENCES items (id) ON DELETE RESTRICT,
	expected     INTEGER NOT NULL CHECK (expected >= 0),
	counted      INTEGER NOT NULL CHECK (counted >= 0),
	unit_cost    INTEGER CHECK (unit_cost IS NULL OR unit_cost BETWEEN 0 AND 1000000000000),
	line_cost    INTEGER NOT NULL CHECK (line_cost BETWEEN 0 AND 9007199254740991),
	cause        TEXT    CHECK (cause IS NULL OR cause IN ('edit', 'recost', 'void', 'restore')),
	version      INTEGER NOT NULL CHECK (version >= 1),
	removed_at   INTEGER,
	created_at   INTEGER NOT NULL,
	updated_at   INTEGER NOT NULL,
	-- A cost is refused on a change of zero or less.
	CHECK (unit_cost IS NULL OR counted > expected),
	UNIQUE (stocktake_id, line_no)
) STRICT;

-- An item appears once among a stocktake's live lines.
CREATE UNIQUE INDEX stocktake_lines_live_item ON stocktake_lines (stocktake_id, item_id)
WHERE removed_at IS NULL;

-- A line's rows are read by item, for the ledger and for the references.
CREATE INDEX stocktake_lines_item_id ON stocktake_lines (item_id);

CREATE TABLE stocktake_lines_history (
	history_id   INTEGER PRIMARY KEY AUTOINCREMENT,
	id           INTEGER NOT NULL,
	stocktake_id INTEGER NOT NULL,
	line_no      INTEGER NOT NULL,
	item_id      INTEGER NOT NULL,
	expected     INTEGER NOT NULL,
	counted      INTEGER NOT NULL,
	unit_cost    INTEGER,
	line_cost    INTEGER NOT NULL,
	cause        TEXT,
	version      INTEGER NOT NULL,
	removed_at   INTEGER,
	created_at   INTEGER NOT NULL,
	updated_at   INTEGER NOT NULL,
	UNIQUE (id, version)
) STRICT;

-- The recorded ledger reads every version of an item's lines.
CREATE INDEX stocktake_lines_history_item_id ON stocktake_lines_history (item_id);

CREATE TRIGGER stocktake_lines_history_never_updated
BEFORE UPDATE ON stocktake_lines_history
BEGIN
	SELECT RAISE(ABORT, 'stocktake line history is never changed');
END;

CREATE TRIGGER stocktake_lines_history_never_deleted
BEFORE DELETE ON stocktake_lines_history
BEGIN
	SELECT RAISE(ABORT, 'stocktake line history is never deleted');
END;

CREATE TRIGGER stocktake_lines_never_deleted
BEFORE DELETE ON stocktake_lines
BEGIN
	SELECT RAISE(ABORT, 'stocktake lines are never deleted; remove them instead');
END;

CREATE TRIGGER stocktake_lines_version_must_rise
BEFORE UPDATE ON stocktake_lines
WHEN NEW.version <= OLD.version
BEGIN
	SELECT RAISE(ABORT, 'a stocktake line update must raise the version');
END;

-- The ledger follows a line's item through every version of it, so a changed
-- item is a removal and a new line.
CREATE TRIGGER stocktake_lines_item_fixed
BEFORE UPDATE OF item_id ON stocktake_lines
WHEN NEW.item_id IS NOT OLD.item_id
BEGIN
	SELECT RAISE(ABORT, 'a stocktake line keeps its item');
END;

CREATE TRIGGER stocktake_lines_keep_version
AFTER UPDATE ON stocktake_lines
BEGIN
	INSERT INTO stocktake_lines_history (
		id, stocktake_id, line_no, item_id, expected, counted, unit_cost, line_cost, cause,
		version, removed_at, created_at, updated_at
	)
	VALUES (
		OLD.id, OLD.stocktake_id, OLD.line_no, OLD.item_id, OLD.expected, OLD.counted, OLD.unit_cost, OLD.line_cost,
		OLD.cause, OLD.version, OLD.removed_at, OLD.created_at, OLD.updated_at
	);
END;

CREATE TRIGGER stocktake_lines_cost_needs_currency_insert
BEFORE INSERT ON stocktake_lines
WHEN NOT EXISTS (SELECT 1 FROM currency)
BEGIN
	SELECT RAISE(ABORT, 'no cost can be stored before the currency is set');
END;

CREATE TRIGGER stocktake_lines_cost_needs_currency_update
BEFORE UPDATE OF unit_cost, line_cost ON stocktake_lines
WHEN NOT EXISTS (SELECT 1 FROM currency)
BEGIN
	SELECT RAISE(ABORT, 'no cost can be stored before the currency is set');
END;

-- Stock as it stands now: each live line's quantity, dated when its document
-- was made, brought back for a refund, taken out for a sale, a return or
-- waste. A stocktake line gives the change it found, counted less expected,
-- and none when that is zero. Costs are read from the lines. Neither view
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
WHERE l.removed_at IS NULL
UNION ALL
SELECT l.item_id, 'refund' AS kind, l.refund_id AS document_id, l.line_no, l.version,
	r.created_at AS at, l.quantity
FROM refund_lines AS l
JOIN refunds AS r ON r.id = l.refund_id
WHERE l.removed_at IS NULL
UNION ALL
SELECT l.item_id, 'return' AS kind, l.purchase_return_id AS document_id, l.line_no, l.version,
	r.created_at AS at, -l.quantity
FROM purchase_return_lines AS l
JOIN purchase_returns AS r ON r.id = l.purchase_return_id
WHERE l.removed_at IS NULL
UNION ALL
SELECT l.item_id, 'waste' AS kind, l.waste_id AS document_id, l.line_no, l.version,
	w.created_at AS at, -l.quantity
FROM waste_lines AS l
JOIN wastes AS w ON w.id = l.waste_id
WHERE l.removed_at IS NULL
UNION ALL
SELECT l.item_id, 'stocktake' AS kind, l.stocktake_id AS document_id, l.line_no, l.version,
	s.created_at AS at, l.counted - l.expected
FROM stocktake_lines AS l
JOIN stocktakes AS s ON s.id = l.stocktake_id
WHERE l.removed_at IS NULL AND l.counted <> l.expected;

-- Stock as it was recorded: one row for each version of a line, current or
-- kept, whose quantity differs from the version before it. A removed version
-- counts as none on hand, so its row takes back what the line had. A version
-- that changes only a cost or a price has no row. Sale, return and waste lines
-- count what they took out as negative; a stocktake line counts counted less
-- expected, so a version that changes neither has no row. The six kinds of line
-- number their IDs apart, so each line is followed within its item and kind,
-- the item first so a filter on the item reaches the scan of the lines.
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
	UNION ALL
	SELECT 'refund', id, refund_id, line_no, item_id, version, updated_at, removed_at, quantity
	FROM refund_lines_history
	UNION ALL
	SELECT 'refund', id, refund_id, line_no, item_id, version, updated_at, removed_at, quantity
	FROM refund_lines
	UNION ALL
	SELECT 'return', id, purchase_return_id, line_no, item_id, version, updated_at, removed_at, -quantity
	FROM purchase_return_lines_history
	UNION ALL
	SELECT 'return', id, purchase_return_id, line_no, item_id, version, updated_at, removed_at, -quantity
	FROM purchase_return_lines
	UNION ALL
	SELECT 'waste', id, waste_id, line_no, item_id, version, updated_at, removed_at, -quantity
	FROM waste_lines_history
	UNION ALL
	SELECT 'waste', id, waste_id, line_no, item_id, version, updated_at, removed_at, -quantity
	FROM waste_lines
	UNION ALL
	SELECT 'stocktake', id, stocktake_id, line_no, item_id, version, updated_at, removed_at, counted - expected
	FROM stocktake_lines_history
	UNION ALL
	SELECT 'stocktake', id, stocktake_id, line_no, item_id, version, updated_at, removed_at, counted - expected
	FROM stocktake_lines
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
