-- Line ?2 of the refund ?1 at version 1, made at ?6 (Unix milliseconds),
-- bringing back ?5 units of the item ?4 from the sale line with ID ?3.
INSERT INTO refund_lines (refund_id, line_no, sale_line_id, item_id, quantity, version, created_at, updated_at)
VALUES (?1, ?2, ?3, ?4, ?5, 1, ?6, ?6);
