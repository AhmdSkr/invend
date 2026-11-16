-- The last column says whether any price is stored, which the partial index
-- items_priced answers.
SELECT code, exponent, symbol, version,
	EXISTS (SELECT 1 FROM items WHERE selling_price IS NOT NULL)
FROM currency WHERE id = 1;
