-- How many versions item ?1 has recorded: the live row and each kept one. No
-- row means there is no such item.
SELECT 1 + (SELECT count(*) FROM items_history WHERE id = ?1)
FROM items WHERE id = ?1;
