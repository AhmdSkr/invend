-- Changes the code only if the version still matches. The symbol resets to
-- the new code's default, but stays when the code is the one already set. The
-- database raises the version.
UPDATE currency
SET symbol = CASE WHEN code = ?1 THEN symbol ELSE ?3 END, code = ?1, exponent = ?2, updated_at = ?4
WHERE id = 1 AND version = ?5;
