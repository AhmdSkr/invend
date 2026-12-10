-- A new line of the waste ?1 at version 1, made at ?6 (Unix milliseconds). ?5
-- is what the units taken out cost.
INSERT INTO waste_lines (waste_id, line_no, item_id, quantity, line_cost, cause, version, created_at, updated_at)
VALUES (?1, ?2, ?3, ?4, ?5, NULL, 1, ?6, ?6);
