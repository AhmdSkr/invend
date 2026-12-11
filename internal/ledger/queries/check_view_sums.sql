-- What the quantities of the item ?1 add up to in the corrected ledger and in
-- the recorded one; 0 for an item with no row.
SELECT
	(SELECT coalesce(sum(quantity), 0) FROM ledger_corrected WHERE item_id = ?1),
	(SELECT coalesce(sum(quantity), 0) FROM ledger_recorded WHERE item_id = ?1);
