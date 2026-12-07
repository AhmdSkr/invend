-- Restores the voided return ?3 at version ?2, at ?1 (Unix milliseconds). Its
-- date stays. It changes nothing unless the header's version is below ?2.
UPDATE purchase_returns
SET voided_at = NULL, version = ?2, updated_at = ?1
WHERE id = ?3 AND voided_at IS NOT NULL AND version < ?2;
