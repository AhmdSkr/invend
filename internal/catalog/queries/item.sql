SELECT id, sku, name, description, unit, category, selling_price,
	EXISTS (SELECT 1 FROM item_images WHERE item_id = items.id),
	version, archived_at, created_at, updated_at
FROM items WHERE id = ?;
