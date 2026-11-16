-- Whether setting this code and exponent would change a currency that prices
-- are stored in.
SELECT EXISTS (SELECT 1 FROM currency WHERE code <> ? OR exponent <> ?)
	AND EXISTS (SELECT 1 FROM items WHERE selling_price IS NOT NULL);
