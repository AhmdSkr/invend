-- The units on hand and their value for the item ?; no row means none.
SELECT quantity, value FROM item_stock WHERE item_id = ?;
