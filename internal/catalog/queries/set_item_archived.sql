-- Archives the item at ?1, or unarchives it when ?1 is NULL, only if the
-- version still matches.
UPDATE items SET archived_at = ?1, updated_at = ?2, version = version + 1
WHERE id = ?3 AND version = ?4;
