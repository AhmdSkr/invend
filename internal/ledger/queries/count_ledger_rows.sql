-- The fallback for a page past the end, which has no total of its own: how
-- many rows the item ?1 has in the ledger view {view}, which is replaced by
-- a name from a fixed list before the statement is prepared.
SELECT count(*) FROM {view} WHERE item_id = ?1;
