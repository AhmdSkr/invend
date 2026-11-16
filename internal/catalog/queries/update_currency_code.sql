-- Changes the code only if the version still matches. The symbol resets to
-- the new code's default, but stays when the code is the one already set.
UPDATE currency
SET symbol = CASE WHEN code = ?1 THEN symbol ELSE ?3 END, code = ?1, exponent = ?2, version = version + 1
WHERE id = 1 AND version = ?4
RETURNING code, exponent, symbol, version,
	EXISTS (SELECT 1 FROM items WHERE selling_price IS NOT NULL);
