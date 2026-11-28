-- The SKU of the item ?, and whether it is archived.
SELECT sku, archived_at IS NOT NULL FROM items WHERE id = ?;
