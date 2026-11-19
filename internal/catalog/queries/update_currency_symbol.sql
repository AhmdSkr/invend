-- Changes the symbol only if the version still matches. The database raises
-- the version.
UPDATE currency SET symbol = ?, updated_at = ?
WHERE id = 1 AND version = ?;
