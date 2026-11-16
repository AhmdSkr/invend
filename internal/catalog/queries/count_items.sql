-- Counts what list_items.sql lists; see there for the parameters.
SELECT count(*) FROM items
WHERE (?1 IS NULL OR lower(sku) LIKE ?1 ESCAPE '\' OR lower(name) LIKE ?1 ESCAPE '\')
	AND (?2 IS NULL OR category = ?2)
	AND (?3 OR archived_at IS NULL);
