-- Sets the note of the live return ?4 to ?1 at version ?2, changed at ?3
-- (Unix milliseconds) by an edit. It changes nothing unless the header's
-- version is below ?2.
UPDATE purchase_returns
SET note = ?1, version = ?2, updated_at = ?3
WHERE id = ?4 AND voided_at IS NULL AND version < ?2;
