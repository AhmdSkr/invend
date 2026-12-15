-- What the stock of every item is worth, archived ones too.
SELECT coalesce(sum(value), 0) FROM item_stock;
