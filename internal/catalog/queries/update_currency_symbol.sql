UPDATE currency SET symbol = ?, version = version + 1
WHERE id = 1 AND version = ?
RETURNING code, exponent, symbol, version,
	EXISTS (SELECT 1 FROM items WHERE selling_price IS NOT NULL);
