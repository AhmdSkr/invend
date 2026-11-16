INSERT INTO items (sku, name, description, unit, category, selling_price, created_at, updated_at)
VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?7)
RETURNING id;
