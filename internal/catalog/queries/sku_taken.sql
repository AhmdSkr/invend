-- The sku column ignores ASCII case, so this does too.
SELECT EXISTS (SELECT 1 FROM items WHERE sku = ? AND id <> ?);
