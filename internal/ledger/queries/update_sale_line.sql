-- Sets the live line ?7 of the sale ?6 to quantity ?1 at unit price ?2, at
-- version ?4, changed at ?5 (Unix milliseconds) by an edit. ?3 is what the
-- units taken out now cost, or NULL to leave the cost as it is. It changes
-- nothing unless the line is still at version ?8.
UPDATE sale_lines
SET quantity = ?1, unit_price = ?2, line_cost = coalesce(?3, line_cost), cause = 'edit', version = ?4, updated_at = ?5
WHERE sale_id = ?6 AND line_no = ?7 AND removed_at IS NULL AND version = ?8;
