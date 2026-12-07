-- Line ?2 of the return ?1 at version 1, made at ?6 (Unix milliseconds),
-- sending back ?5 units of the item ?4 from the purchase line with ID ?3.
INSERT INTO purchase_return_lines (purchase_return_id, line_no, purchase_line_id, item_id, quantity, version, created_at, updated_at)
VALUES (?1, ?2, ?3, ?4, ?5, 1, ?6, ?6);
