-- A new line of the purchase ?1 at version 1, made at ?6 (Unix milliseconds).
INSERT INTO purchase_lines (purchase_id, line_no, item_id, quantity, returned, unit_cost, cause, version, created_at, updated_at)
VALUES (?1, ?2, ?3, ?4, 0, ?5, NULL, 1, ?6, ?6);
