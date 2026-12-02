-- A line an edit adds to the sale ?1 at version ?7, made at ?8 (Unix
-- milliseconds). ?6 is what the units taken out cost.
INSERT INTO sale_lines (sale_id, line_no, item_id, quantity, refunded, unit_price, line_cost, cause, version, created_at, updated_at)
VALUES (?1, ?2, ?3, ?4, 0, ?5, ?6, 'edit', ?7, ?8, ?8);
