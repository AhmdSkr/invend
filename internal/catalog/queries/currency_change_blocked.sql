-- Whether setting this code and exponent would change a currency that prices
-- or costs are stored in: any listed price, or any stock row.
SELECT EXISTS (SELECT 1 FROM currency WHERE code <> ? OR exponent <> ?)
	AND (EXISTS (SELECT 1 FROM items WHERE selling_price IS NOT NULL)
		OR EXISTS (SELECT 1 FROM item_stock));
