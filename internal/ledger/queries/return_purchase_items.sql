-- Each line of the purchase ?1, removed ones too, by line number, with its
-- item's SKU and whether that item is archived now.
SELECT l.line_no, i.sku, i.archived_at IS NOT NULL
FROM purchase_lines AS l
JOIN items AS i ON i.id = l.item_id
WHERE l.purchase_id = ?1
ORDER BY l.line_no;
