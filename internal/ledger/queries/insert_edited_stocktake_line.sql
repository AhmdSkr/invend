-- A line an edit adds to the stocktake ?1 at version ?8, made at ?9 (Unix
-- milliseconds). ?4 is what the books held and ?5 what was counted. ?6 is the
-- cost typed for each unit found, or NULL for none, and ?7 what the units
-- found or taken out cost.
INSERT INTO stocktake_lines (
	stocktake_id, line_no, item_id, expected, counted, unit_cost, line_cost, cause, version, created_at, updated_at
)
VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, 'edit', ?8, ?9, ?9);
