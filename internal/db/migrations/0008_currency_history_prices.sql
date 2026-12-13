-- A price an item once had is kept in its history for ever and shown in the
-- current currency, so the currency is fixed once any price is in the history
-- too. Moves no data.

CREATE INDEX items_history_priced ON items_history (history_id) WHERE selling_price IS NOT NULL;

DROP TRIGGER currency_fixed_once_priced;
DROP TRIGGER currency_kept_once_priced;
DROP TRIGGER currency_not_replaced_once_priced;

CREATE TRIGGER currency_fixed_once_priced
BEFORE UPDATE OF code, exponent ON currency
WHEN (NEW.code IS NOT OLD.code OR NEW.exponent IS NOT OLD.exponent)
	AND (EXISTS (SELECT 1 FROM items WHERE selling_price IS NOT NULL)
		OR EXISTS (SELECT 1 FROM items_history WHERE selling_price IS NOT NULL)
		OR EXISTS (SELECT 1 FROM item_stock))
BEGIN
	SELECT RAISE(ABORT, 'the currency cannot change once a price or a cost is stored');
END;

CREATE TRIGGER currency_kept_once_priced
BEFORE DELETE ON currency
WHEN EXISTS (SELECT 1 FROM items WHERE selling_price IS NOT NULL)
	OR EXISTS (SELECT 1 FROM items_history WHERE selling_price IS NOT NULL)
	OR EXISTS (SELECT 1 FROM item_stock)
BEGIN
	SELECT RAISE(ABORT, 'the currency cannot be removed once a price or a cost is stored');
END;

CREATE TRIGGER currency_not_replaced_once_priced
BEFORE INSERT ON currency
WHEN EXISTS (SELECT 1 FROM items WHERE selling_price IS NOT NULL)
	OR EXISTS (SELECT 1 FROM items_history WHERE selling_price IS NOT NULL)
	OR EXISTS (SELECT 1 FROM item_stock)
BEGIN
	SELECT RAISE(ABORT, 'the currency cannot change once a price or a cost is stored');
END;
