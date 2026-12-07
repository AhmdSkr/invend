-- A line an edit adds to the refund ?1 at version ?6, made at ?7 (Unix
-- milliseconds), bringing back ?5 units of the item ?4 from the sale line with
-- ID ?3.
INSERT INTO refund_lines (refund_id, line_no, sale_line_id, item_id, quantity, cause, version, created_at, updated_at)
VALUES (?1, ?2, ?3, ?4, ?5, 'edit', ?6, ?7, ?7);
