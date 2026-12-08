-- Every line of every refund of the sale ?1, removed ones too, with the
-- version that last wrote it and when it was removed, by refund ID then line
-- order. A line's price is its sale line's unit price as it is now. A refund
-- with no lines has no row. One statement, so everything read is from the
-- same moment.
SELECT l.refund_id, l.line_no, sl.line_no, l.item_id, l.quantity, sl.unit_price, l.version, l.removed_at
FROM refunds AS r
JOIN refund_lines AS l ON l.refund_id = r.id
JOIN sale_lines AS sl ON sl.id = l.sale_line_id
WHERE r.sale_id = ?1
ORDER BY l.refund_id, l.line_no;
