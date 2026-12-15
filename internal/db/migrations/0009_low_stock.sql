-- An item's optional low-stock threshold: the stock on hand at or below which
-- it is low. NULL is no threshold, and every item already stored gets it, with
-- no new version.

ALTER TABLE items ADD COLUMN low_stock_threshold INTEGER
	CHECK (low_stock_threshold BETWEEN 0 AND 1000000000);
ALTER TABLE items_history ADD COLUMN low_stock_threshold INTEGER;

-- As before, now keeping the threshold too.
DROP TRIGGER items_keep_version;

CREATE TRIGGER items_keep_version
AFTER UPDATE ON items
WHEN NEW.version = OLD.version
BEGIN
	INSERT INTO items_history (
		id, sku, name, description, unit, category, selling_price, image_id,
		version, archived_at, created_at, updated_at, tags, low_stock_threshold
	)
	VALUES (
		OLD.id, OLD.sku, OLD.name, OLD.description, OLD.unit, OLD.category, OLD.selling_price, OLD.image_id,
		OLD.version, OLD.archived_at, OLD.created_at, OLD.updated_at,
		(SELECT coalesce(group_concat(tag, ','), '')
		FROM (SELECT tag FROM item_tags WHERE item_id = OLD.id ORDER BY tag)),
		OLD.low_stock_threshold
	);
	UPDATE items SET version = OLD.version + 1 WHERE id = OLD.id;
END;
