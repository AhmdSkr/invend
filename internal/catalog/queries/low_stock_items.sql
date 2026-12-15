-- Up to ?1 of the low items, the least stocked first, then by name ignoring
-- ASCII case, then ID. An item is low as in list_items.sql: not archived, with
-- no more on hand than its threshold. No stock row holds 0, and no threshold
-- compares as unknown, so is never low.
SELECT i.id, i.name, coalesce(s.quantity, 0), i.low_stock_threshold
FROM items AS i
LEFT JOIN item_stock AS s ON s.item_id = i.id
WHERE i.archived_at IS NULL AND coalesce(s.quantity, 0) <= i.low_stock_threshold
ORDER BY 3, i.name COLLATE NOCASE, i.id
LIMIT ?1;
