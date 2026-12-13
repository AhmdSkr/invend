-- The last column says whether the currency is in use: a price is stored,
-- which the partial index items_priced answers, or an item once had one, which
-- items_history_priced answers, or any stock exists.
SELECT code, exponent, symbol, version,
	EXISTS (SELECT 1 FROM items WHERE selling_price IS NOT NULL)
		OR EXISTS (SELECT 1 FROM items_history WHERE selling_price IS NOT NULL)
		OR EXISTS (SELECT 1 FROM item_stock)
FROM currency WHERE id = 1;
