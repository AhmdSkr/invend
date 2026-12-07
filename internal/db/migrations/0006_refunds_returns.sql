-- Refunds, which bring back stock a sale took out, purchase returns, which
-- send back stock a purchase brought in, and the two views that read stock
-- movements now with both. Moves no data.
--
-- As for sales and purchases, these rows get their version from the code. The
-- database only refuses a version that does not rise, and keeps the row each
-- update replaces. None of these rows is ever deleted.

-- The views are made again below with refunds and returns.
DROP VIEW ledger_corrected;
DROP VIEW ledger_recorded;

CREATE TABLE refunds (
	id         INTEGER PRIMARY KEY,
	sale_id    INTEGER NOT NULL REFERENCES sales (id) ON DELETE RESTRICT,
	note       TEXT    CHECK (note IS NULL OR note <> ''),
	-- NULL while the refund is live.
	voided_at  INTEGER,
	version    INTEGER NOT NULL CHECK (version >= 1),
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
) STRICT;

-- A sale's refunds are read with it.
CREATE INDEX refunds_sale_id ON refunds (sale_id);

CREATE TABLE refunds_history (
	history_id INTEGER PRIMARY KEY AUTOINCREMENT,
	id         INTEGER NOT NULL,
	sale_id    INTEGER NOT NULL,
	note       TEXT,
	voided_at  INTEGER,
	version    INTEGER NOT NULL,
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL,
	UNIQUE (id, version)
) STRICT;

CREATE TRIGGER refunds_history_never_updated
BEFORE UPDATE ON refunds_history
BEGIN
	SELECT RAISE(ABORT, 'refund history is never changed');
END;

CREATE TRIGGER refunds_history_never_deleted
BEFORE DELETE ON refunds_history
BEGIN
	SELECT RAISE(ABORT, 'refund history is never deleted');
END;

CREATE TRIGGER refunds_never_deleted
BEFORE DELETE ON refunds
BEGIN
	SELECT RAISE(ABORT, 'refunds are never deleted; void them instead');
END;

-- The code sets the new version; a write that leaves it alone is a mistake.
CREATE TRIGGER refunds_version_must_rise
BEFORE UPDATE ON refunds
WHEN NEW.version <= OLD.version
BEGIN
	SELECT RAISE(ABORT, 'a refund update must raise the version');
END;

-- Its lines name lines of its sale, so the refund keeps the sale.
CREATE TRIGGER refunds_sale_fixed
BEFORE UPDATE OF sale_id ON refunds
WHEN NEW.sale_id IS NOT OLD.sale_id
BEGIN
	SELECT RAISE(ABORT, 'a refund keeps its sale');
END;

CREATE TRIGGER refunds_keep_version
AFTER UPDATE ON refunds
BEGIN
	INSERT INTO refunds_history (id, sale_id, note, voided_at, version, created_at, updated_at)
	VALUES (OLD.id, OLD.sale_id, OLD.note, OLD.voided_at, OLD.version, OLD.created_at, OLD.updated_at);
END;

-- A removed line stays as a row, with its line number; removed_at is NULL
-- while the line is live. Each line brings back units of one line of the
-- refund's sale, and holds that line's item.
CREATE TABLE refund_lines (
	id           INTEGER PRIMARY KEY,
	refund_id    INTEGER NOT NULL REFERENCES refunds (id) ON DELETE RESTRICT,
	line_no      INTEGER NOT NULL CHECK (line_no BETWEEN 1 AND 200),
	sale_line_id INTEGER NOT NULL REFERENCES sale_lines (id) ON DELETE RESTRICT,
	item_id      INTEGER NOT NULL REFERENCES items (id) ON DELETE RESTRICT,
	quantity     INTEGER NOT NULL CHECK (quantity BETWEEN 1 AND 1000000000),
	cause        TEXT    CHECK (cause IS NULL OR cause IN ('edit', 'void', 'restore')),
	version      INTEGER NOT NULL CHECK (version >= 1),
	removed_at   INTEGER,
	created_at   INTEGER NOT NULL,
	updated_at   INTEGER NOT NULL,
	UNIQUE (refund_id, line_no)
) STRICT;

-- A sale line appears once among a refund's live lines.
CREATE UNIQUE INDEX refund_lines_live_sale_line ON refund_lines (refund_id, sale_line_id)
WHERE removed_at IS NULL;

-- A line's rows are read by item, for the ledger and for the references.
CREATE INDEX refund_lines_item_id ON refund_lines (item_id);

-- What a sale line has had refunded is read from the lines naming it.
CREATE INDEX refund_lines_sale_line_id ON refund_lines (sale_line_id);

CREATE TABLE refund_lines_history (
	history_id   INTEGER PRIMARY KEY AUTOINCREMENT,
	id           INTEGER NOT NULL,
	refund_id    INTEGER NOT NULL,
	line_no      INTEGER NOT NULL,
	sale_line_id INTEGER NOT NULL,
	item_id      INTEGER NOT NULL,
	quantity     INTEGER NOT NULL,
	cause        TEXT,
	version      INTEGER NOT NULL,
	removed_at   INTEGER,
	created_at   INTEGER NOT NULL,
	updated_at   INTEGER NOT NULL,
	UNIQUE (id, version)
) STRICT;

-- The recorded ledger reads every version of an item's lines.
CREATE INDEX refund_lines_history_item_id ON refund_lines_history (item_id);

CREATE TRIGGER refund_lines_history_never_updated
BEFORE UPDATE ON refund_lines_history
BEGIN
	SELECT RAISE(ABORT, 'refund line history is never changed');
END;

CREATE TRIGGER refund_lines_history_never_deleted
BEFORE DELETE ON refund_lines_history
BEGIN
	SELECT RAISE(ABORT, 'refund line history is never deleted');
END;

CREATE TRIGGER refund_lines_never_deleted
BEFORE DELETE ON refund_lines
BEGIN
	SELECT RAISE(ABORT, 'refund lines are never deleted; remove them instead');
END;

CREATE TRIGGER refund_lines_version_must_rise
BEFORE UPDATE ON refund_lines
WHEN NEW.version <= OLD.version
BEGIN
	SELECT RAISE(ABORT, 'a refund line update must raise the version');
END;

-- A line has no sale of its own to point a foreign key at, so this holds it
-- to its refund's sale, and to the item of the sale line it names.
CREATE TRIGGER refund_lines_match_sale_line
BEFORE INSERT ON refund_lines
WHEN NOT EXISTS (
	SELECT 1
	FROM sale_lines AS l
	JOIN refunds AS r ON r.sale_id = l.sale_id
	WHERE l.id = NEW.sale_line_id AND r.id = NEW.refund_id AND l.item_id = NEW.item_id
)
BEGIN
	SELECT RAISE(ABORT, 'a refund line must name a line of its refund''s sale, with that line''s item');
END;

-- The ledger follows a line's item through every version of it, so a changed
-- refund, sale line or item is a removal and a new line.
CREATE TRIGGER refund_lines_fixed
BEFORE UPDATE OF refund_id, sale_line_id, item_id ON refund_lines
WHEN NEW.refund_id IS NOT OLD.refund_id
	OR NEW.sale_line_id IS NOT OLD.sale_line_id
	OR NEW.item_id IS NOT OLD.item_id
BEGIN
	SELECT RAISE(ABORT, 'a refund line keeps its refund, its sale line and its item');
END;

CREATE TRIGGER refund_lines_keep_version
AFTER UPDATE ON refund_lines
BEGIN
	INSERT INTO refund_lines_history (
		id, refund_id, line_no, sale_line_id, item_id, quantity, cause,
		version, removed_at, created_at, updated_at
	)
	VALUES (
		OLD.id, OLD.refund_id, OLD.line_no, OLD.sale_line_id, OLD.item_id, OLD.quantity, OLD.cause,
		OLD.version, OLD.removed_at, OLD.created_at, OLD.updated_at
	);
END;

CREATE TABLE purchase_returns (
	id          INTEGER PRIMARY KEY,
	purchase_id INTEGER NOT NULL REFERENCES purchases (id) ON DELETE RESTRICT,
	note        TEXT    CHECK (note IS NULL OR note <> ''),
	-- NULL while the return is live.
	voided_at   INTEGER,
	version     INTEGER NOT NULL CHECK (version >= 1),
	created_at  INTEGER NOT NULL,
	updated_at  INTEGER NOT NULL
) STRICT;

-- A purchase's returns are read with it.
CREATE INDEX purchase_returns_purchase_id ON purchase_returns (purchase_id);

CREATE TABLE purchase_returns_history (
	history_id  INTEGER PRIMARY KEY AUTOINCREMENT,
	id          INTEGER NOT NULL,
	purchase_id INTEGER NOT NULL,
	note        TEXT,
	voided_at   INTEGER,
	version     INTEGER NOT NULL,
	created_at  INTEGER NOT NULL,
	updated_at  INTEGER NOT NULL,
	UNIQUE (id, version)
) STRICT;

CREATE TRIGGER purchase_returns_history_never_updated
BEFORE UPDATE ON purchase_returns_history
BEGIN
	SELECT RAISE(ABORT, 'purchase return history is never changed');
END;

CREATE TRIGGER purchase_returns_history_never_deleted
BEFORE DELETE ON purchase_returns_history
BEGIN
	SELECT RAISE(ABORT, 'purchase return history is never deleted');
END;

CREATE TRIGGER purchase_returns_never_deleted
BEFORE DELETE ON purchase_returns
BEGIN
	SELECT RAISE(ABORT, 'purchase returns are never deleted; void them instead');
END;

CREATE TRIGGER purchase_returns_version_must_rise
BEFORE UPDATE ON purchase_returns
WHEN NEW.version <= OLD.version
BEGIN
	SELECT RAISE(ABORT, 'a purchase return update must raise the version');
END;

-- Its lines name lines of its purchase, so the return keeps the purchase.
CREATE TRIGGER purchase_returns_purchase_fixed
BEFORE UPDATE OF purchase_id ON purchase_returns
WHEN NEW.purchase_id IS NOT OLD.purchase_id
BEGIN
	SELECT RAISE(ABORT, 'a purchase return keeps its purchase');
END;

CREATE TRIGGER purchase_returns_keep_version
AFTER UPDATE ON purchase_returns
BEGIN
	INSERT INTO purchase_returns_history (id, purchase_id, note, voided_at, version, created_at, updated_at)
	VALUES (OLD.id, OLD.purchase_id, OLD.note, OLD.voided_at, OLD.version, OLD.created_at, OLD.updated_at);
END;

-- As for refund lines: each line sends back units of one line of the
-- return's purchase, and holds that line's item.
CREATE TABLE purchase_return_lines (
	id                 INTEGER PRIMARY KEY,
	purchase_return_id INTEGER NOT NULL REFERENCES purchase_returns (id) ON DELETE RESTRICT,
	line_no            INTEGER NOT NULL CHECK (line_no BETWEEN 1 AND 200),
	purchase_line_id   INTEGER NOT NULL REFERENCES purchase_lines (id) ON DELETE RESTRICT,
	item_id            INTEGER NOT NULL REFERENCES items (id) ON DELETE RESTRICT,
	quantity           INTEGER NOT NULL CHECK (quantity BETWEEN 1 AND 1000000000),
	cause              TEXT    CHECK (cause IS NULL OR cause IN ('edit', 'void', 'restore')),
	version            INTEGER NOT NULL CHECK (version >= 1),
	removed_at         INTEGER,
	created_at         INTEGER NOT NULL,
	updated_at         INTEGER NOT NULL,
	UNIQUE (purchase_return_id, line_no)
) STRICT;

-- A purchase line appears once among a return's live lines.
CREATE UNIQUE INDEX purchase_return_lines_live_purchase_line ON purchase_return_lines (purchase_return_id, purchase_line_id)
WHERE removed_at IS NULL;

-- A line's rows are read by item, for the ledger and for the references.
CREATE INDEX purchase_return_lines_item_id ON purchase_return_lines (item_id);

-- What a purchase line has had returned is read from the lines naming it.
CREATE INDEX purchase_return_lines_purchase_line_id ON purchase_return_lines (purchase_line_id);

CREATE TABLE purchase_return_lines_history (
	history_id         INTEGER PRIMARY KEY AUTOINCREMENT,
	id                 INTEGER NOT NULL,
	purchase_return_id INTEGER NOT NULL,
	line_no            INTEGER NOT NULL,
	purchase_line_id   INTEGER NOT NULL,
	item_id            INTEGER NOT NULL,
	quantity           INTEGER NOT NULL,
	cause              TEXT,
	version            INTEGER NOT NULL,
	removed_at         INTEGER,
	created_at         INTEGER NOT NULL,
	updated_at         INTEGER NOT NULL,
	UNIQUE (id, version)
) STRICT;

-- The recorded ledger reads every version of an item's lines.
CREATE INDEX purchase_return_lines_history_item_id ON purchase_return_lines_history (item_id);

CREATE TRIGGER purchase_return_lines_history_never_updated
BEFORE UPDATE ON purchase_return_lines_history
BEGIN
	SELECT RAISE(ABORT, 'purchase return line history is never changed');
END;

CREATE TRIGGER purchase_return_lines_history_never_deleted
BEFORE DELETE ON purchase_return_lines_history
BEGIN
	SELECT RAISE(ABORT, 'purchase return line history is never deleted');
END;

CREATE TRIGGER purchase_return_lines_never_deleted
BEFORE DELETE ON purchase_return_lines
BEGIN
	SELECT RAISE(ABORT, 'purchase return lines are never deleted; remove them instead');
END;

CREATE TRIGGER purchase_return_lines_version_must_rise
BEFORE UPDATE ON purchase_return_lines
WHEN NEW.version <= OLD.version
BEGIN
	SELECT RAISE(ABORT, 'a purchase return line update must raise the version');
END;

-- A line has no purchase of its own to point a foreign key at, so this holds
-- it to its return's purchase, and to the item of the purchase line it names.
CREATE TRIGGER purchase_return_lines_match_purchase_line
BEFORE INSERT ON purchase_return_lines
WHEN NOT EXISTS (
	SELECT 1
	FROM purchase_lines AS l
	JOIN purchase_returns AS r ON r.purchase_id = l.purchase_id
	WHERE l.id = NEW.purchase_line_id AND r.id = NEW.purchase_return_id AND l.item_id = NEW.item_id
)
BEGIN
	SELECT RAISE(ABORT, 'a purchase return line must name a line of its return''s purchase, with that line''s item');
END;

-- The ledger follows a line's item through every version of it, so a changed
-- return, purchase line or item is a removal and a new line.
CREATE TRIGGER purchase_return_lines_fixed
BEFORE UPDATE OF purchase_return_id, purchase_line_id, item_id ON purchase_return_lines
WHEN NEW.purchase_return_id IS NOT OLD.purchase_return_id
	OR NEW.purchase_line_id IS NOT OLD.purchase_line_id
	OR NEW.item_id IS NOT OLD.item_id
BEGIN
	SELECT RAISE(ABORT, 'a purchase return line keeps its return, its purchase line and its item');
END;

CREATE TRIGGER purchase_return_lines_keep_version
AFTER UPDATE ON purchase_return_lines
BEGIN
	INSERT INTO purchase_return_lines_history (
		id, purchase_return_id, line_no, purchase_line_id, item_id, quantity, cause,
		version, removed_at, created_at, updated_at
	)
	VALUES (
		OLD.id, OLD.purchase_return_id, OLD.line_no, OLD.purchase_line_id, OLD.item_id, OLD.quantity, OLD.cause,
		OLD.version, OLD.removed_at, OLD.created_at, OLD.updated_at
	);
END;

-- Stock as it stands now: each live line's quantity, dated when its document
-- was made, brought back for a refund, taken out for a sale or a return.
-- Costs are read from the lines. Neither view promises an order; readers
-- order by at, kind, document and line.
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
WHERE l.removed_at IS NULL;

-- Stock as it was recorded: one row for each version of a line, current or
-- kept, whose quantity differs from the version before it. A removed version
-- counts as none on hand, so its row takes back what the line had. A version
-- that changes only a cost or a price has no row. Sale and return lines count
-- what they took out as negative. The four kinds of line number their IDs
-- apart, so each line is followed within its item and kind, the item first so
-- a filter on the item reaches the scan of the lines.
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
