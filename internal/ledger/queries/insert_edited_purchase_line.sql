-- A line an edit adds to the purchase ?1 at version ?6, made at ?7 (Unix
-- milliseconds).
INSERT INTO purchase_lines (purchase_id, line_no, item_id, quantity, returned, unit_cost, cause, version, created_at, updated_at)
VALUES (?1, ?2, ?3, ?4, 0, ?5, 'edit', ?6, ?7, ?7);
