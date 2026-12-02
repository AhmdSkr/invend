-- Sets the text of the live sale ?6 at version ?4, changed at ?5 (Unix
-- milliseconds) by an edit. It changes nothing unless the header's version is
-- below ?4.
UPDATE sales
SET client = ?1, reference = ?2, note = ?3, version = ?4, updated_at = ?5
WHERE id = ?6 AND voided_at IS NULL AND version < ?4;
