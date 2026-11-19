-- The first currency. The caller has checked none exists; the conflict clause
-- makes sure a second is never written over the first.
INSERT INTO currency (id, code, exponent, symbol, updated_at) VALUES (1, ?, ?, ?, ?)
ON CONFLICT (id) DO NOTHING
RETURNING code, exponent, symbol, version,
	EXISTS (SELECT 1 FROM items WHERE selling_price IS NOT NULL);
