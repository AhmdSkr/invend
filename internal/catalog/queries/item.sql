SELECT id, sku, name, description, unit, category, selling_price,
	image_id,
	version, archived_at, created_at, updated_at
FROM items WHERE id = ?;
