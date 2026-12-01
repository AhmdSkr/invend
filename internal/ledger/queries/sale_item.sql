-- The SKU and unit of the item ?, and whether it is archived.
SELECT sku, unit, archived_at IS NOT NULL FROM items WHERE id = ?;
