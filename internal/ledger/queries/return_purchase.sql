-- Raises the live purchase ?3 to version ?1, changed at ?2 (Unix
-- milliseconds) by a return of it. It changes nothing unless the header's
-- version is below ?1.
UPDATE purchases
SET version = ?1, updated_at = ?2
WHERE id = ?3 AND voided_at IS NULL AND version < ?1;
