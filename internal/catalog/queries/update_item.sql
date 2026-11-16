-- Writes every field, only if the version still matches.
UPDATE items
SET sku = ?1, name = ?2, description = ?3, unit = ?4, category = ?5, selling_price = ?6,
	updated_at = ?7, version = version + 1
WHERE id = ?8 AND version = ?9;
