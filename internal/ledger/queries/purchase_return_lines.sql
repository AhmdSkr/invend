-- Every line of every return of the purchase ?1, removed ones too, with the
-- version that last wrote it and when it was removed, by return ID then line
-- order. A line's cost is its purchase line's unit cost as it is now. A
-- return with no lines has no row. One statement, so everything read is from
-- the same moment.
SELECT l.purchase_return_id, l.line_no, pl.line_no, l.item_id, l.quantity, pl.unit_cost, l.version, l.removed_at
FROM purchase_returns AS r
JOIN purchase_return_lines AS l ON l.purchase_return_id = r.id
JOIN purchase_lines AS pl ON pl.id = l.purchase_line_id
WHERE r.purchase_id = ?1
ORDER BY l.purchase_return_id, l.line_no;
